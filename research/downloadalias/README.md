# Download alias lookup experiment

This package is an isolated research model, not an enabled proxy feature.
It deliberately does not modify native checksums, app sync, or HTTP answers.

Local standard-library validation: Go 1.23.2, gofmt, GO111MODULE=off go vet,
go test -race -v -count=1 and -race -count=10. The 21 named TestResolve
subtests and concurrent-observation test passed on synthetic byte strings.
The original model was subsequently tested with project Go 1.26.12 in the native metadata contract workflow.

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

## Native metadata adapter

The new research adapter registers one JSON key per emitted SHA256 through the
native API, under the current caller credentials. A bounded cursor scan builds
an owner-scoped in-memory index and reads metadata only for eligible ordinary
own timeline JXL assets. Rebuild invalidates the old generation on failure.
Search results can include partners; the owner is explicitly checked. Lookup
hashes streams with a size bound and rereads the source and metadata. No mobile
sync checkpoints are touched. Native metadata is writable by the owner: a
candidate is not proof. Proof requires a fresh observation from a trusted
converter of the exact source bytes. The headless E2E uses an independent stock
proxy to compare actual download digests; it does not yet wire a converter
callback into the upload path or emit a duplicate response. The scan is not an
atomic snapshot of Immich; pagination under concurrent changes, background
refresh, performance on large libraries, native request validation, and durable
proof remain open. No feature is enabled in the production proxy.

## Opt-in actual download hook

Research only: IO_RESEARCH_DOWNLOAD_ALIASES=true on this branch enables an
observation after successful JXL-to-JPEG conversion, before the input spool
is removed. Default off. One bearer or API key, ordinary full GET, only the
edited query preference, own active ordinary timeline JXL, and 128 MiB per
spooled file. Optional native API writes have a three-second context deadline;
errors leave download bytes/status unchanged. HEAD/ranges and shared links
are excluded; a cache entry initially prepared for HEAD/range can miss an
observation on a later GET, intentionally safe. This is not a proof of delivery
to the device. It records a produced derivative, not backup/deletion status.
No automatic index service, upload short circuit, or mobile sync changes.

## Upload shadow pilot

IO_RESEARCH_UPLOAD_ALIAS_SHADOW=true enables a log-only check on ordinary JPEG
uploads before normal conversion, default off. No change to upload response or
sync. Strict basic multipart allowlist, one authenticated caller, no query,
32 scanned assets / 128 records, five-second context, 128 MiB source/output
hash bound, nonblocking shared download slot. The proof uses the actual native
B spool and configured download converter, and rechecks the candidate. A miss
or error has no effect. Full per-upload scan is explicitly a small-library
research strategy, not production design. No durable proof or backup authority.

## Profile-neutral shadow observation

The research hooks now use native image type/MIME and native original name,
safe extensions and the active download task list, rather than a fixed JXL to
JPEG pair. A fresh conversion must reproduce the uploaded bytes and its output
extension must match the upload. A missing or changed download task causes a
miss; actual output still follows the regular upload engine. The E2E suite
adds a synthetic user-configurable WebP/PNG profile, not a required profile.
This is observation only, not a guarantee of safe reuse for arbitrary tasks,
video, RAW, motion or other complex images. The active upload policy, native
C duplicate priority and reuse validation remain separate prerequisites.

## Native preflight gate

The shadow performs native bulk-upload-check using the actual uploaded SHA1
before index lookup and checks C and B together after fresh byte proof. Any
native C hit, including trash or an external library, suppresses the optional
alias candidate. The B result must be the same active candidate ID. The native
API requires upload permission; malformed or unexpected responses fail closed.
This does not change ordinary upload behavior or reserve an asset atomically.
No claim is made that the stock regular upload path itself prioritizes C over
its converted output. Active upload policy and safe delivery remain separate.

## Active upload policy assessment

Research observation now follows the actual regular conversion, before the
outgoing multipart is built. Keep, failure and unchecked output cannot be
replaced. Actual B and D digests/sizes, the original and new marker fields,
output extension and active task/config identity are compared conservatively.
Equal B/D bytes need no new mechanism. Different bytes, even with compatible
markers, need explicit policy; matching config fingerprints are not proof
that arbitrary commands have equivalent results. No result or marker is
modified; the normal engine remains authoritative. The generic E2E includes
an explicit PNG Keep policy with the same download task and exact byte proof.

## Explicit experimental output reuse

IO_RESEARCH_REUSE_DOWNLOADS=true (default off) permits selecting an existing
verified B instead of different regular D, after the regular engine and the
conservative assessment. This opt-in explicitly allows a different byte
output, not a guarantee of equivalent arbitrary task behavior. Keep and
changed configuration remain fallback. A separate copy of B is checked with
the engine's normal checker and size check under its semaphore, then hashed
again and the native preflight repeated. Native upload receives actual bytes
and a truthful C->B reuse marker, with no synthetic response or old history.
The original C and regular result remain until upload cleanup. No automatic
retry after an uncertain native response. No new mobile sync alias, no
client deletion authorization. Research limits and index scalability remain.

## Reuse delivery and audit

The regular result is retained independently until multipart assembly succeeds.
A local assembly failure before any upstream upload restores the regular result
and its marker; the failed candidate and partial multipart are removed. A native
response or ambiguous network failure never triggers another upload. A selected
reuse does not refresh the existing marker on a duplicate response; its C->B
marker is only supplied to native creation. The normal delivery audit records
the actual reused output checksum and size, not the unused regular result.

## Direct persistent hint index

The active research path no longer scans the library on upload. After native
metadata registration, a disposable hint is stored below the existing undone
volume (.download-alias-index), keyed by owner and actual SHA256. A fresh
process uses the same mounted volume. Lookup does not retain credentials and
requires current caller owner/asset/metadata reads and fresh byte proof. The
cache contains IDs and digests only; 256 shards with 512 entries per shard,
2 KiB maximum record, no eviction of ambiguity, atomic rename under local
nonblocking flock. Full/corrupt/missing/unavailable cache falls back normally.
No automatic recovery of earlier native metadata is implemented here: a new
converted download repopulates the cache. Native metadata remains unchanged.
The old bounded scanner is retained for research tests, not the upload path.
Local Linux filesystem only; no distributed lock or multi-host guarantee.

## Index scaling and bounded contention

The scaling regression populates 10,000 synthetic hints through Remember,
then measures 100 direct lookups with exactly 3 native requests per hit.
A separate real Immich E2E exceeds the previous 32-asset scan limit with
36 active assets. Capacity tests use a reduced test shard and verify that
existing entries and conflicts can still be recorded when full. Concurrent
local writers may retry flock briefly (100ms); timeout or I/O errors remain
cache misses, not an upload error or a global uniqueness guarantee.

## Explicit native metadata recovery

RestoreFromNative is a research maintenance API, not an upload path or a
new HTTP endpoint. It takes an explicitly supplied caller Native client,
asset and record limits, and uses the existing bounded scanner. A failed
scan publishes nothing; a later local write failure may leave partial hints.
Conflicts remain poisoned, existing entries are not deleted, no native
metadata writes or ACKs occur. Run on a quiet library; pagination is not a
snapshot. The recovered hints still require current authorization and actual
byte proof. No public maintenance CLI or automatic refresh is implemented.
Retention stays bounded and non-destructive; existing metadata is not pruned.

## Sync compatibility boundary

See [SYNC_BOUNDARY.md](SYNC_BOUNDARY.md) for the pinned official app source
contract and real reuse/incremental sync characterization. No extra C asset
projection has been enabled; backup matching and cleanup share checksums.

The mobile lifecycle source-contract test is independent of the optimizer E2E. It exercises official backup SQL and the relevant cleanup/trash-selection predicates without modifying the app or any media.

## Explicit maintenance command (research build)

```sh
immich-optimizer research-download-alias-recover \\
  -immich_url http://immich-server:2283 \\
  -undone_dir /undone \\
  -api_key_file /run/secrets/immich_recovery_key \\
  -max_assets 100000 -max_records 100000 -timeout 15m
```

Run against a trusted direct Immich URL and the same existing undone volume
and OS user as the optimizer. Use HTTPS when crossing untrusted networks.
One owner-scoped API key with UserRead, AssetRead and search permission as
required by the native endpoints; no write key needed. The key is read from
a bounded file, never supplied on the command line; no default credentials,
normal configuration loading, server, sync ACKs or native writes. Explicit
limits, cancellable context and output counts; an incomplete local write may
leave partial untrusted hints. Existing hints/conflicts are not deleted.
This command does not turn on reuse or enable mobile deletion. The research
flags are unchanged; no production release or default behavior change.

## Configured experimental mode

The regular settings table now exposes `IO_PROXY_DOWNLOAD_REUSE` /
`-proxy_download_reuse`, default `off`. `observe` records converted-download
hints and checks eligible uploads without replacing the ordinary output.
`reuse` also enables optional verified reuse. The three historical
IO_RESEARCH_* switches are no longer read by the CLI. This is intentionally
a single explicit mode; no implicit enablement from old flags or a profile.
The existing pass-through flags and task/Keep/checker gates still apply.
No new mobile checksum projection or local cleanup authorization. The mode
uses the current shared undone volume for its disposable cache. The
maintenance subcommand remains experimental until release review.

## Local cache retention

Keep the fixed bound of 256 shards with 512 entries each (131,072 theoretical
maximum, uneven shards may fill earlier). At most 2 KiB JSON per record plus
filesystem overhead. No automatic eviction or access-time updates. Explicit
maintenance previews by default:

```sh
immich-optimizer research-download-alias-prune -undone_dir /undone -older_than 2160h
# Add -apply only to remove the listed category of eligible hints.
```

The age is time since the cache record was last written, not last access or
media age. Minimum 24h, default 90 days. Only valid, nonambiguous, older local
hints are removed under the same shard lock. Ambiguous, malformed, symlink
and unrelated entries are preserved. No native API requests, no media or
native metadata deletion, no mobile sync changes. Pruning can reduce hit
rate; new downloads or explicit recovery can repopulate hints. Native
metadata is intentionally retained and is not subject to this local cap.
The cache volume must be trusted, local and private to the optimizer.

## Bundled profile1 compatibility

The actual reuse E2E now uses the unmodified bundled lossy JPEG XL profile
in addition to the generic user-defined WebP/PNG profile. It independently
measures B, C and regular D in a second account, verifies the real proof
and native response. Under the revised library-storage policy, eligible
existing B can be reused even if its byte length exceeds D: adding a new D
would consume additional storage, while native duplicate B consumes no new
media bytes. Both outputs must still be smaller than C. Matching bytes B=D
already deduplicate normally. All proof, profile, Keep, authorization,
checker and native preflight gates remain. No profile changes or claim of
quality equivalence. Native preflight is not an atomic reservation: if B
disappears before the native upload, Immich may create a new B, which may be
larger than D but is still smaller than C. No source asset is deleted by
this feature. One fixture is not a universal format or quality guarantee.
