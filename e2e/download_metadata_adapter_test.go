//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/miguelangel-nubla/immich-optimizer/research/downloadalias"
)

func TestDownloadMetadataAdapter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	u, other := newUser(t), newUser(t)
	env := map[string]string{"IO_MODE":"proxy", "IO_TASKS_FILE":"/cfg/profile1/tasks.yaml"}
	_, proxy := startOptimizer(t, env, true, sharedDir(t)+":/undone")
	status, out := u.upload(t, proxy, filepath.Join(mediaDir,"photo.jpg"), "photo.jpg", nil)
	if status != http.StatusCreated { t.Fatalf("upload: %d %v",status,out) }
	a := u.waitReady(t,out["id"])
	before := u.marker(t,a.ID)
	get := func(base string) []byte {
		t.Helper()
		req,err:=http.NewRequestWithContext(ctx,http.MethodGet,base+"/api/assets/"+a.ID+"/original?edited=true",nil)
		if err!=nil{t.Fatal(err)}
		req.Header.Set(u.key[0],u.key[1])
		resp,err:=httpc.Do(req)
		if err!=nil{t.Fatal(err)}
		defer resp.Body.Close()
		data,err:=io.ReadAll(io.LimitReader(resp.Body,1<<20))
		if err!=nil||resp.StatusCode!=http.StatusOK||len(data)==0||len(data)>=1<<20{t.Fatalf("download: %d %v",resp.StatusCode,err)}
		return data
	}
	client := func(base string, caller *user)*downloadalias.Native{
		t.Helper()
		h:=make(http.Header)
		h.Set(caller.key[0],caller.key[1])
		n,err:=downloadalias.NewNative(base,h,nil)
		if err!=nil{t.Fatal(err)}
		return n
	}
	const limit=1<<20
	stored,emitted:=get(immichURL),get(proxy)
	n:=client(immichURL,u)
	m,err:=n.Register(ctx,a.ID,bytes.NewReader(stored),bytes.NewReader(emitted),limit)
	if err!=nil{t.Fatalf("register: %v",err)}
	t.Log("adapter registered actual emitted digests")
	if _,err:=n.Register(ctx,a.ID,bytes.NewReader(emitted),bytes.NewReader(stored),limit);err==nil{t.Fatal("incorrect source accepted")}
	_,cold:=startOptimizer(t,env,true,sharedDir(t)+":/undone")
	idx:=downloadalias.NewIndex(client(cold,u))
	if err:=idx.Rebuild(ctx,100,100);err!=nil{t.Fatalf("cold index rebuild: %v",err)}
	lookup:=func(data []byte)(downloadalias.Candidate,bool){return idx.Lookup(ctx,bytes.NewReader(data),limit)}
	c,ok:=lookup(emitted)
	if !ok||c.Asset.ID!=a.ID||c.Metadata!=m{t.Fatal("cold lookup lost genuine record")}
	bd,err:=downloadalias.HashStream(bytes.NewReader(get(immichURL)),limit)
	if err!=nil{t.Fatal(err)}
	cd,err:=downloadalias.HashStream(bytes.NewReader(get(cold)),limit)
	if err!=nil||!c.Proof(bd,cd){t.Fatal("independent cold download did not match record")}
	t.Log("cold index recovered candidate and independent download reproduced digests")
	edited:=append(append([]byte{},emitted...),1)
	if _,ok:=lookup(edited);ok{t.Fatal("edited input matched")}
	foreign:=downloadalias.NewIndex(client(cold,other))
	if err:=foreign.Rebuild(ctx,100,100);err!=nil{t.Fatalf("foreign rebuild: %v",err)}
	if _,ok:=foreign.Lookup(ctx,bytes.NewReader(emitted),limit);ok{t.Fatal("foreign index matched")}
	t.Log("edited bytes and other account do not match")
	fd,err:=downloadalias.HashStream(bytes.NewReader(edited),limit)
	if err!=nil{t.Fatal(err)}
	fake:=downloadalias.Metadata{V:1,SHA256:fd.SHA256,SHA1:fd.SHA1,StoredSHA1:hex.EncodeToString(c.Asset.Stored[:]),Size:fd.Size}
	key:="immich-optimizer-download-"+fd.SHA256
	endpoint:="/assets/"+a.ID+"/metadata"
	must(t,u.key,http.MethodPut,endpoint,map[string]any{"items":[]map[string]any{{"key":key,"value":fake}}},nil)
	if err:=idx.Rebuild(ctx,100,100);err!=nil{t.Fatal(err)}
	f,ok:=lookup(edited)
	if !ok||f.Proof(bd,cd){t.Fatal("forged record was not treated as an unproven candidate")}
	t.Log("forged metadata yields hint only, fails byte proof")
	if err:=idx.Rebuild(ctx,100,1);err==nil{t.Fatal("record cap not enforced")}
	if _,ok:=lookup(emitted);ok{t.Fatal("failed rebuild retained old generation")}
	must(t,u.key,http.MethodDelete,endpoint+"/"+key,nil,nil)
	if err:=idx.Rebuild(ctx,100,100);err!=nil{t.Fatal(err)}
	must(t,u.key,http.MethodDelete,"/assets",map[string]any{"ids":[]string{a.ID}},nil)
	if _,ok:=lookup(emitted);ok{t.Fatal("trashed source returned candidate")}
	must(t,u.key,http.MethodPost,"/trash/restore/assets",map[string]any{"ids":[]string{a.ID}},nil)
	if err:=idx.Rebuild(ctx,100,100);err!=nil{t.Fatal(err)}
	if _,ok:=lookup(emitted);!ok{t.Fatal("restored source missing after rebuild")}
	must(t,u.key,http.MethodDelete,endpoint+"/immich-optimizer-download-"+m.SHA256,nil,nil)
	if _,ok:=lookup(emitted);ok{t.Fatal("deleted metadata still returns candidate")}
	if !reflect.DeepEqual(before,u.marker(t,a.ID))||!bytes.Equal(stored,get(immichURL))||len(u.live(t))!=1{t.Fatal("adapter altered original asset or marker")}
	t.Log("download metadata adapter checks passed")
}
