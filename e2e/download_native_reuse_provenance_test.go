//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
)

// TestDownloadNativeReuseProvenance is a test-only candidate for reusing
// an already encoded file. B is uploaded as actual bytes with a new C->B
// marker; no fabricated checksum header or synthetic response is involved.
func TestDownloadNativeReuseProvenance(t *testing.T) {
	ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second)
	defer cancel()
	u:=newUser(t)
	env:=map[string]string{"IO_MODE":"proxy","IO_TASKS_FILE":"/cfg/profile1/tasks.yaml"}
	_,proxy:=startOptimizer(t,env,true,sharedDir(t)+":/undone")
	status,out:=u.upload(t,proxy,filepath.Join(mediaDir,"photo.jpg"),"photo.jpg",nil)
	if status!=http.StatusCreated{t.Fatalf("initial upload: %d %v",status,out)}
	a:=u.waitReady(t,out["id"])
	before:=u.marker(t,a.ID)
	if before==nil||a.OriginalMimeType!="image/jxl"{t.Fatal("expected converted source")}
	get:=func(base,id string)[]byte{
		t.Helper()
		req,err:=http.NewRequestWithContext(ctx,http.MethodGet,base+"/api/assets/"+id+"/original?edited=false",nil)
		if err!=nil{t.Fatal(err)}
		req.Header.Set(u.key[0],u.key[1])
		resp,err:=httpc.Do(req);if err!=nil{t.Fatal(err)}
		defer resp.Body.Close()
		data,err:=io.ReadAll(io.LimitReader(resp.Body,1<<20))
		if err!=nil||resp.StatusCode!=http.StatusOK||len(data)==0||len(data)>=1<<20{t.Fatalf("download: %d %v",resp.StatusCode,err)}
		return data
	}
	b,c:=get(immichURL,a.ID),get(proxy,a.ID)
	_,cold:=startOptimizer(t,env,true,sharedDir(t)+":/undone")
	if !bytes.Equal(c,get(cold,a.ID)){t.Fatal("independent download not byte identical")}
	bSum,cSum:=sha1.Sum(b),sha1.Sum(c)
	bHex,cHex:=hex.EncodeToString(bSum[:]),hex.EncodeToString(cSum[:])
	if bHex==cHex||len(b)>=len(c)||base64.StdEncoding.EncodeToString(bSum[:])!=a.Checksum||before["original.sha1"]==cHex{t.Fatal("fixture does not show beneficial lossy reuse")}
	p:=filepath.Join(t.TempDir(),"download.jxl")
	if err:=os.WriteFile(p,b,0600);err!=nil{t.Fatal(err)}
	cPath:=filepath.Join(t.TempDir(),"download.jpg")
	if err:=os.WriteFile(cPath,c,0600);err!=nil{t.Fatal(err)}
	// Record only this upload's input and actual delivery bytes, never copy
	// the deleted asset's original A, library state, name, or asset ID.
	m:=entity.Marker{
		V:entity.MarkerVersion,SHA1:cHex,Size:int64(len(c)),OriginalName:"download.jpg",
		OutputSHA1:bHex,OutputSize:int64(len(b)),OutputName:"download.jxl",
		Task:"research-verified-download-reuse",Source:string(entity.SourceProxy),
		Optimizer:"research-contract",At:time.Now().UTC(),
	}
	metadata,err:=m.MergeIntoMetadata("");if err!=nil{t.Fatal(err)}
	fields:=map[string]string{"metadata":metadata}
	status,out=u.upload(t,immichURL,p,"download.jxl",fields)
	if status!=http.StatusOK||out["id"]!=a.ID||out["status"]!="duplicate"{t.Fatalf("native duplicate: %d %v",status,out)}
	if len(u.live(t))!=1||!reflect.DeepEqual(before,u.marker(t,a.ID))||!bytes.Equal(b,get(immichURL,a.ID)){t.Fatal("existing asset or marker modified")}
	// Stock proxy still projects A, not C, for the existing asset.
	hidden:=hiddenLines(syncThrough(t,u,proxy))
	if len(hidden)!=1||hidden[0].Data["checksum"]==base64.StdEncoding.EncodeToString(cSum[:]){t.Fatal("existing marker projection unexpectedly changed")}
	t.Log("existing B duplicate ignores new C-to-B marker; existing A marker and projection survive")
	// Native C can already exist independently. The native preflight must
	// be consulted for C before any future reuse decision.
	status,out=u.upload(t,immichURL,cPath,"download.jpg",nil)
	if status!=http.StatusCreated||out["id"]==a.ID||out["id"]==""{t.Fatalf("native C create: %d %v",status,out)}
	cID:=out["id"]
	u.waitReady(t,cID)
	check:=func(sum [sha1.Size]byte)(string,string,bool){
		t.Helper()
		var result struct{Results []struct{Action,AssetID string;IsTrashed bool} `json:"results"`}
		must(t,u.key,http.MethodPost,"/assets/bulk-upload-check",map[string]any{"assets":[]map[string]string{{"id":"probe","checksum":base64.StdEncoding.EncodeToString(sum[:])}}},&result)
		if len(result.Results)!=1{t.Fatal("unexpected bulk response")}
		x:=result.Results[0];return x.Action,x.AssetID,x.IsTrashed
	}
	if action,id,trash:=check(cSum);action!="reject"||id!=cID||trash{t.Fatal("native C identity lost")}
	if action,id,trash:=check(bSum);action!="reject"||id!=a.ID||trash{t.Fatal("native B identity lost")}
	t.Log("native C and B can coexist with independent IDs; native C must take precedence")
	// Remove only disposable fixture assets and wait for actual DB removal.
	must(t,u.key,http.MethodDelete,"/assets",map[string]any{"ids":[]string{a.ID,cID},"force":true},nil)
	deadline:=time.Now().Add(20*time.Second)
	for{
		ba,_,_:=check(bSum);ca,_,_:=check(cSum)
		if ba=="accept"&&ca=="accept"{break}
		if time.Now().After(deadline)||ctx.Err()!=nil{t.Fatal("force deletion did not settle")}
		time.Sleep(200*time.Millisecond)
	}
	status,out=u.upload(t,immichURL,p,"download.jxl",fields)
	if status!=http.StatusCreated||out["id"]==a.ID||out["id"]==cID||out["id"]==""{t.Fatalf("native recreation: %d %v",status,out)}
	id:=out["id"]
	u.waitReady(t,id)
	after:=u.marker(t,id)
	if after["original.sha1"]!=cHex||after["latest.sha1"]!=bHex||after["versions.count"]!=float64(2)||after["original.name"]!="download.jpg"||!bytes.Equal(b,get(immichURL,id))||len(u.live(t))!=1{t.Fatal("new asset provenance or bytes incorrect")}
	// Unmodified optimizer sync logic should recognize this new marker's
	// real C checksum without needing a new hidden-ID implementation.
	hidden=hiddenLines(syncThrough(t,u,cold))
	found:=false
	for _,h:=range hidden{if h.Data["checksum"]==base64.StdEncoding.EncodeToString(cSum[:])&&h.Data["ownerId"]==u.id&&h.Data["deletedAt"]==nil&&h.Data["id"]!=id{found=true}}
	if !found{t.Fatal("stock sync did not project new C marker")}
	t.Log("recreated B has only truthful C-to-B provenance and stock sync projects C")
	t.Logf("actual byte sizes: compatible JPEG %d, reused JXL %d",len(c),len(b))
	t.Log("download native reuse provenance checks passed")
}
