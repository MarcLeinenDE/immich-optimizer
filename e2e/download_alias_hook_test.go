//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/research/downloadalias"
)

// TestDownloadAliasHook compares the opt-in actual conversion hook against
// the unchanged default download path. It never suppresses a re-upload.
func TestDownloadAliasHook(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	u := newUser(t)
	env := map[string]string{"IO_MODE":"proxy", "IO_TASKS_FILE":"/cfg/profile1/tasks.yaml"}
	_, stock := startOptimizer(t, env, true, sharedDir(t)+":/undone")
	status, out := u.upload(t, stock, filepath.Join(mediaDir,"photo.jpg"), "photo.jpg", nil)
	if status != http.StatusCreated { t.Fatalf("upload: %d %v",status,out) }
	a := u.waitReady(t,out["id"])
	before := u.marker(t,a.ID)
	get := func(base string,auth [2]string,method,query,rangeHeader string)(int,[]byte){
		t.Helper()
		req,err:=http.NewRequestWithContext(ctx,method,base+"/api/assets/"+a.ID+"/original"+query,nil)
		if err!=nil{t.Fatal(err)}
		req.Header.Set(auth[0],auth[1])
		if rangeHeader!=""{req.Header.Set("Range",rangeHeader)}
		resp,err:=httpc.Do(req)
		if err!=nil{t.Fatal(err)}
		defer resp.Body.Close()
		data,err:=io.ReadAll(io.LimitReader(resp.Body,1<<20))
		if err!=nil||len(data)>=1<<20{t.Fatalf("download read: %v",err)}
		return resp.StatusCode,data
	}
	code,stored:=get(immichURL,u.key,http.MethodGet,"?edited=true","")
	if code!=http.StatusOK{t.Fatal("original download failed")}
	code,emitted:=get(stock,u.key,http.MethodGet,"?edited=true","")
	if code!=http.StatusOK||bytes.Equal(stored,emitted){t.Fatal("fixture not converted")}
	bd,err:=downloadalias.HashStream(bytes.NewReader(stored),1<<20);if err!=nil{t.Fatal(err)}
	cd,err:=downloadalias.HashStream(bytes.NewReader(emitted),1<<20);if err!=nil{t.Fatal(err)}
	key:="immich-optimizer-download-"+cd.SHA256
	endpoint:="/assets/"+a.ID+"/metadata/"+key
	missing:=func(){
		t.Helper()
		code:=call(t,u.key,http.MethodGet,endpoint,nil,nil)
		if code!=http.StatusBadRequest&&code!=http.StatusNotFound{t.Fatalf("unexpected metadata status: %d",code)}
	}
	missing()
	t.Log("default converted download did not write alias")
	env["IO_RESEARCH_DOWNLOAD_ALIASES"]="true"
	_, limitedProxy:=startOptimizer(t,env,true,sharedDir(t)+":/undone")
	var limited struct{Secret string `json:"secret"`}
	must(t,u.session,http.MethodPost,"/api-keys",map[string]any{"name":"download-no-update","permissions":[]string{"asset.read","asset.download","user.read"}},&limited)
	if limited.Secret==""{t.Fatal("no limited key")}
	code,got:=get(limitedProxy,[2]string{"x-api-key",limited.Secret},http.MethodGet,"?edited=true","")
	if code!=http.StatusOK||!bytes.Equal(got,emitted){t.Fatal("failed metadata write changed download")}
	missing()
	t.Log("metadata permission failure leaves compatible download unchanged")
	_, partial:=startOptimizer(t,env,true,sharedDir(t)+":/undone")
	code,got=get(partial,u.key,http.MethodGet,"?edited=true","bytes=0-31")
	if code!=http.StatusPartialContent||!bytes.Equal(got,emitted[:32]){t.Fatal("range response changed")}
	missing()
	_, enabled:=startOptimizer(t,env,true,sharedDir(t)+":/undone")
	code,got=get(enabled,u.key,http.MethodGet,"?edited=true","")
	if code!=http.StatusOK||!bytes.Equal(got,emitted){t.Fatal("opt-in changed download")}
	var row struct{Value downloadalias.Metadata `json:"value"`}
	must(t,u.key,http.MethodGet,endpoint,nil,&row)
	if row.Value.SHA256!=cd.SHA256||row.Value.SHA1!=cd.SHA1||row.Value.StoredSHA1!=bd.SHA1||row.Value.Size!=cd.Size{t.Fatalf("wrong recorded digest: %v",row.Value)}
	t.Log("actual conversion hook persisted correct digests")
	h:=make(http.Header);h.Set(u.key[0],u.key[1])
	n,err:=downloadalias.NewNative(immichURL,h,nil);if err!=nil{t.Fatal(err)}
	idx:=downloadalias.NewIndex(n)
	if err:=idx.Rebuild(ctx,100,100);err!=nil{t.Fatal(err)}
	c,ok:=idx.Lookup(ctx,bytes.NewReader(emitted),1<<20)
	if !ok||c.Asset.ID!=a.ID||!c.Proof(bd,cd){t.Fatal("independent index did not recover hook observation")}
	if !reflect.DeepEqual(before,u.marker(t,a.ID))||len(u.live(t))!=1{t.Fatal("hook altered marker or asset count")}
	code,got=get(immichURL,u.key,http.MethodGet,"?edited=true","")
	if code!=http.StatusOK||!bytes.Equal(got,stored){t.Fatal("hook altered stored media")}
	t.Log("download alias hook checks passed")
}
