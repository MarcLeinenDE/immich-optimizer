package proxy

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/miguelangel-nubla/immich-optimizer/internal/domain/entity"
	"github.com/miguelangel-nubla/immich-optimizer/research/downloadalias"
)

// An optional capability, not a change to the existing converter interface.
type reuseValidator interface{
	ValidateReusedOutput(context.Context,string,string)error
}

// tryReuseDownload preserves the regular output on every failure before the
// native request. It never issues a second upload after an ambiguous response.
func (s *Server) tryReuseDownload(ctx context.Context,n *downloadalias.Native,idx *downloadalias.Index,c downloadalias.Candidate,b downloadalias.Digests,src string,t *targetPart,limit int64){
	checker,ok:=s.conv.(reuseValidator)
	if !ok||ctx.Err()!=nil||t.res==nil||t.res.Marker==nil{return}
	regular:=t.res
	f,err:=os.CreateTemp("","io-reused-*"+filepath.Ext(regular.DeliverName))
	if err!=nil{return}
	path:=f.Name()
	selected:=false
	defer func(){if !selected{_ = os.Remove(path)}}()
	in,err:=os.Open(src)
	if err!=nil{_ = f.Close();return}
	size,err:=io.Copy(f,io.LimitReader(in,limit+1))
	_ = in.Close()
	closeErr:=f.Close()
	if err!=nil||closeErr!=nil||size!=b.Size||size>limit{return}
	if err:=checker.ValidateReusedOutput(ctx,t.srcPath,path);err!=nil{return}
	in,err=os.Open(path);if err!=nil{return}
	actual,err:=downloadalias.HashStream(in,limit);_ = in.Close()
	if err!=nil||actual!=b||ctx.Err()!=nil{return}
	// Recheck ownership, current snapshot, native C miss and active B hit
	// after the additional checker. The native API has no reservation.
	in,err=os.Open(t.srcPath);if err!=nil{return}
	current,ok:=idx.Lookup(ctx,in,limit);_ = in.Close()
	if !ok||current!=c||!n.ReusePreflight(ctx,c)||ctx.Err()!=nil{return}
	// New provenance must describe actual C->B reuse, not claim that the
	// regular command produced B or copy the existing asset's A history.
	m:=*regular.Marker
	m.OutputSHA1,m.OutputSize=b.SHA1,b.Size
	m.Task,m.TaskCommand="download-derivative-reuse",""
	m.Earlier=nil
	m.Replaces,m.State,m.Note="","",""
	m.Kept=false
	next:=*regular
	next.DeliverPath,next.OutputSize,next.Marker=path,b.Size,&m
	// Keep the regular output alive through native multipart construction;
	// original input remains the source for existing audit/undone handling.
	next.Release=func(){_ = os.Remove(path);regular.Release()}
	t.res=&next
	selected=true
	s.logger.Printf("Research upload alias: selected verified stored output (explicit opt-in)")
}
