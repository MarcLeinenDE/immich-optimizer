package downloadalias

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDirectIndex(t *testing.T){
	ctx:=context.Background()
	const owner="11111111-1111-4111-8111-111111111111"
	const other="22222222-2222-4222-8222-222222222222"
	const id="33333333-3333-4333-8333-333333333333"
	const id2="44444444-4444-4444-8444-444444444444"
	b,c:=[]byte("stored fixture"),[]byte("download fixture")
	sum:=sha1.Sum(b)
	d,err:=HashStream(bytes.NewReader(c),1024);if err!=nil{t.Fatal(err)}
	a:=Asset{Owner:owner,ID:id,Name:"test.webp",MIME:"image/webp",Stored:sum,Active:true,OwnUpload:true,Ordinary:true}
	m:=Metadata{1,d.SHA256,d.SHA1,hex.EncodeToString(sum[:]),d.Size}
	candidate:=Candidate{a,m}
	var calls,search atomic.Int32
	var trash,remove,denied atomic.Bool
	s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		calls.Add(1)
		w.Header().Set("Content-Type","application/json")
		if denied.Load(){w.WriteHeader(403);return}
		switch{
		case r.URL.Path=="/api/users/me":
			o:=owner;if r.Header.Get("X-Api-Key")=="other"{o=other};_ = json.NewEncoder(w).Encode(map[string]any{"id":o})
		case r.URL.Path=="/api/assets/"+id:
			_ = json.NewEncoder(w).Encode(map[string]any{"id":id,"ownerId":owner,"libraryId":nil,"checksum":base64.StdEncoding.EncodeToString(sum[:]),"type":"IMAGE","originalMimeType":"image/webp","originalFileName":"test.webp","visibility":"timeline","isTrashed":trash.Load(),"isOffline":false,"isEdited":false,"livePhotoVideoId":nil,"duration":nil})
		case r.URL.Path=="/api/assets/"+id+"/metadata/"+prefix+m.SHA256:
			if remove.Load(){w.WriteHeader(404);return}
			_ = json.NewEncoder(w).Encode(map[string]any{"key":prefix+m.SHA256,"value":m})
		default:search.Add(1);w.WriteHeader(500)
		}
	}));defer s.Close()
	makeNative:=func(key string)*Native{h:=http.Header{};h.Set("X-Api-Key",key);n,err:=NewNative(s.URL,h,nil);if err!=nil{t.Fatal(err)};return n}
	n:=makeNative("owner")
	dir:=t.TempDir()
	idx:=NewDirectIndex(dir)
	if err:=idx.Remember(ctx,candidate);err!=nil{t.Fatal(err)}
	// Simulate a new process: all state is disposable on-disk hints.
	idx=NewDirectIndex(dir)
	lookup:=func(n *Native,input []byte)(Candidate,bool){return idx.Lookup(ctx,n,bytes.NewReader(input),1024)}
	if got,ok:=lookup(n,c);!ok||got!=candidate||calls.Load()!=3{t.Fatalf("direct lookup failed: calls=%d",calls.Load())}
	if _,ok:=lookup(makeNative("other"),c);ok{t.Fatal("cross owner")}
	if _,ok:=lookup(n,append(append([]byte(nil),c...),1));ok{t.Fatal("changed input")}
	trash.Store(true);if _,ok:=lookup(n,c);ok{t.Fatal("trash hit")};trash.Store(false)
	remove.Store(true);if _,ok:=lookup(n,c);ok{t.Fatal("removed metadata hit")};remove.Store(false)
	denied.Store(true);if _,ok:=lookup(n,c);ok{t.Fatal("denied hit")};denied.Store(false)
	if err:=idx.Remember(ctx,candidate);err!=nil{t.Fatal(err)}
	conflict:=candidate;conflict.Asset.ID=id2
	if err:=idx.Remember(ctx,conflict);err!=nil{t.Fatal(err)}
	if _,ok:=lookup(n,c);ok{t.Fatal("ambiguous hit")}
	if err:=idx.Remember(ctx,candidate);err!=nil{t.Fatal(err)}
	if _,ok:=lookup(n,c);ok{t.Fatal("ambiguity resurrected")}
	_,path,_:=idx.location(owner,d.SHA256)
	if err:=os.WriteFile(path,[]byte(strings.Repeat("x",maxHintBytes+1)),0600);err!=nil{t.Fatal(err)}
	if _,ok:=lookup(n,c);ok{t.Fatal("corrupt hint hit")}
	if search.Load()!=0{t.Fatal("library search used")}
}
