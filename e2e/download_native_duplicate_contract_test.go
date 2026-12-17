//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// TestDownloadNativeDuplicateContract deliberately uses actual B bytes in a
// normal multipart upload to stock Immich. No false checksum header, synthetic
// HTTP success, production hook or database writes outside native APIs.
func TestDownloadNativeDuplicateContract(t *testing.T) {
	ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second)
	defer cancel()
	u,other:=newUser(t),newUser(t)
	_,proxy:=startOptimizer(t,map[string]string{"IO_MODE":"proxy","IO_TASKS_FILE":"/cfg/profile1/tasks.yaml"},true,sharedDir(t)+":/undone")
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
	sumB,sumC:=sha1.Sum(b),sha1.Sum(c)
	if sumB==sumC||base64.StdEncoding.EncodeToString(sumB[:])!=a.Checksum{t.Fatal("independent download checksum required")}
	p:=filepath.Join(t.TempDir(),"stored.jxl")
	if err:=os.WriteFile(p,b,0600);err!=nil{t.Fatal(err)}
	// This is an ordinary native upload with actual B bytes, not a C request
	// with a substituted checksum. The native server owns the response.
	status,out=u.upload(t,immichURL,p,"stored.jxl",nil)
	if status!=http.StatusOK||out["id"]!=a.ID||out["status"]!="duplicate"{t.Fatalf("native B duplicate: %d %v",status,out)}
	if len(u.live(t))!=1||!reflect.DeepEqual(before,u.marker(t,a.ID))||!bytes.Equal(b,get(immichURL,a.ID)){t.Fatal("native duplicate altered existing asset")}
	t.Log("real B multipart returns native HTTP 200 duplicate; stored bytes, marker and asset count unchanged")
	// Native authorization and DTO validation still execute for the ordinary
	// multipart request, without the early checksum-header shortcut.
	var limited struct{Secret string `json:"secret"`}
	must(t,u.session,http.MethodPost,"/api-keys",map[string]any{"name":"no-upload","permissions":[]string{"asset.read","asset.download","user.read"}},&limited)
	if limited.Secret==""{t.Fatal("limited key absent")}
	upload:=func(auth [2]string,created string)int{
		t.Helper()
		var body bytes.Buffer
		mw:=multipart.NewWriter(&body)
		for k,v:=range map[string]string{"deviceAssetId":"native-contract","deviceId":"e2e","fileCreatedAt":created,"fileModifiedAt":"2019-03-04T05:06:07.000Z"}{
			if err:=mw.WriteField(k,v);err!=nil{t.Fatal(err)}
		}
		part,err:=mw.CreateFormFile("assetData","stored.jxl");if err!=nil{t.Fatal(err)}
		if _,err:=part.Write(b);err!=nil{t.Fatal(err)}
		if err:=mw.Close();err!=nil{t.Fatal(err)}
		req,err:=http.NewRequestWithContext(ctx,http.MethodPost,immichURL+"/api/assets",&body);if err!=nil{t.Fatal(err)}
		req.Header.Set("Content-Type",mw.FormDataContentType())
		req.Header.Set(auth[0],auth[1])
		resp,err:=httpc.Do(req);if err!=nil{t.Fatal(err)}
		defer resp.Body.Close()
		_,_ = io.Copy(io.Discard,io.LimitReader(resp.Body,1<<20))
		return resp.StatusCode
	}
	if code:=upload([2]string{"x-api-key",limited.Secret},"2019-03-04T05:06:07.000Z");code!=http.StatusForbidden&&code!=http.StatusUnauthorized{t.Fatalf("read-only credential upload: %d",code)}
	if code:=upload(u.key,"not-a-date");code!=http.StatusBadRequest{t.Fatalf("invalid date: %d",code)}
	t.Log("native multipart respects upload authorization and DTO validation")
	// Same actual bytes for a different account are not a duplicate.
	status,out=other.upload(t,immichURL,p,"stored.jxl",nil)
	if status!=http.StatusCreated||out["id"]==a.ID||out["id"]==""{t.Fatalf("other owner: %d %v",status,out)}
	t.Log("native B duplicate identity is owner scoped")
	// Native bulk check explicitly exposes trash, native upload duplicate does
	// not. This makes an active check alone insufficient under concurrent trash.
	check:=func(wantTrashed bool){
		t.Helper()
		var result struct{Results []struct{ID,Action,Reason,AssetID string;IsTrashed bool} `json:"results"`}
		must(t,u.key,http.MethodPost,"/assets/bulk-upload-check",map[string]any{"assets":[]map[string]string{{"id":"B","checksum":base64.StdEncoding.EncodeToString(sumB[:])},{"id":"C","checksum":base64.StdEncoding.EncodeToString(sumC[:])}}},&result)
		if len(result.Results)!=2||result.Results[0].ID!="B"||result.Results[0].Action!="reject"||result.Results[0].AssetID!=a.ID||result.Results[0].IsTrashed!=wantTrashed||result.Results[1].ID!="C"||result.Results[1].Action!="accept"{t.Fatalf("bulk result: %+v",result)}
	}
	check(false)
	must(t,u.key,http.MethodDelete,"/assets",map[string]any{"ids":[]string{a.ID}},nil)
	check(true)
	status,out=u.upload(t,immichURL,p,"stored.jxl",nil)
	if status!=http.StatusOK||out["id"]!=a.ID||out["status"]!="duplicate"{t.Fatalf("trashed native duplicate: %d %v",status,out)}
	check(true)
	t.Log("native upload returns duplicate even for trashed asset; bulk check exposes trash")
	must(t,u.key,http.MethodPost,"/trash/restore/assets",map[string]any{"ids":[]string{a.ID}},nil)
	check(false)
	// Model deletion between the proof and the native request. Sending B is
	// NOT a conditional duplicate operation: on miss it creates new B.
	must(t,u.key,http.MethodDelete,"/assets",map[string]any{"ids":[]string{a.ID},"force":true},nil)
	// Force delete queues asynchronous cleanup. Wait for the native checksum
	// index to report an actual miss, rather than assuming DELETE is atomic.
	deadline:=time.Now().Add(20*time.Second)
	for {
		var result struct{Results []struct{Action string} `json:"results"`}
		must(t,u.key,http.MethodPost,"/assets/bulk-upload-check",map[string]any{"assets":[]map[string]string{{"id":"B","checksum":base64.StdEncoding.EncodeToString(sumB[:])}}},&result)
		if len(result.Results)==1&&result.Results[0].Action=="accept"{break}
		if time.Now().After(deadline)||ctx.Err()!=nil{t.Fatal("native force-delete did not remove checksum in time")}
		time.Sleep(200*time.Millisecond)
	}
	status,out=u.upload(t,immichURL,p,"stored.jxl",nil)
	if status!=http.StatusCreated||out["id"]==a.ID||out["id"]==""{t.Fatalf("after permanent delete: %d %v",status,out)}
	newID:=out["id"]
	u.waitReady(t,newID)
	if !bytes.Equal(b,get(immichURL,newID)){t.Fatal("recreated bytes differ")}
	// Native B re-creation lacks the old optimizer provenance by default.
	if m:=u.marker(t,newID);m!=nil{raw,_:=json.Marshal(m);t.Fatalf("unexpected copied marker: %s",raw)}
	t.Log("after source deletion the same native B request creates a new asset without the old provenance")
	t.Log("download native duplicate contract checks passed")
}
