# Download alias lookup experiment

This package is an isolated research model, not an enabled proxy feature.
It deliberately does not modify native checksums, app sync, or HTTP answers.

Local standard-library validation: Go 1.23.2, gofmt, GO111MODULE=off go vet,
go test -race -v -count=1 and -race -count=10. The 21 named TestResolve
subtests and concurrent-observation test passed on synthetic byte strings.
The project Go 1.26.12 build and real Immich integration remain untested.

The caller must establish authenticated ownership, an ordinary active upload
asset, its actual stored checksum, finalized download bytes, native duplicate
priority, and ordinary upload semantics. Never treat a claimed header, XMP,
visual similarity, or this registry alone as backup/deletion authority.
The model hashes complete byte slices; production integration must use the
already-spooled files and streaming hashes, not load arbitrary media in RAM.
No persistence or multi-instance coordination has been selected. Registry
restart/capacity causes misses. Real authorization, native request validation,
metadata/sidecar effects, concurrent delete/restore and revalidation at
commit/response boundaries must be addressed before a duplicate response can
be emitted. Native bulk upload check and sync aliases are separate work.
