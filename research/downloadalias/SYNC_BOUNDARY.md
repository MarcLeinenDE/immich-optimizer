# Download derivative synchronization boundary

Research only, stock Immich v3.4.2 (b6b4b80df113656bfa4872cab31c7319e89438a9),
stock optimizer 86eb5c58 plus isolated research overlay.

## Observed source contracts

- [Backup repository](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/infrastructure/repositories/backup.repository.dart#L37-L55)
  counts owner-scoped checksum matches; its backup selection at lines 98-105
  excludes local assets with a matching remote checksum. It does not exclude
  trashed/hidden remote rows in that matching predicate.
- [Local asset repository](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/infrastructure/repositories/local_asset.repository.dart#L177-L213)
  cleanup joins the same checksum and owner, requires deletedAt null and
  applies cutoff/album exclusions. Remote/local favorite protection is
  conditional on keepFavorites. Hidden visibility/library is not a separate
  exclusion in this predicate.
- [Upload repository](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/repositories/upload.repository.dart#L117-L122)
  treats the native successful response as a remote ID. The foreground
  success handler calls stackEditedUpload; the background handler does too.
  A successful response by itself is not a substitute for the persistent
  checksum match used by backup selection.
- Stock proxy appsync.go projects one A alias per B, and derives its ID
  reversibly from B. It rewrites paths, filters ACKs, follows trash/delete,
  projects EXIF and mobile-app metadata. appsync_ws.go has the matching
  single-original-checksum upload event behavior. Do not silently change A
  to C or reuse A's synthetic ID for a different checksum.

## Safety boundary

C is a compatible derivative, not the original marker A. The download hint,
even when recovered from native metadata, is user-writable and not a
durable authorization to delete local media. The upload reuse path separately
proves exact bytes and native B, but that proof does not currently have a
trusted, revocable sync representation. An ordinary active hidden C asset
would participate in cleanup selection in the official app. Marking it a
favorite is not unconditional protection (keepFavorites can be disabled).
Pretending it is trashed would falsify native state. Do not implement either
shortcut, or copy unrelated iCloud metadata, or issue false backup status.

Next design: distinguish verified durable relationship from search hints,
consider a revocable projection with stable distinct identity and lifecycle
before exposing an active C row. If stock cannot represent backup-only
identity faithfully, leave the limitation explicit and reserve separate
backup/cleanup semantics for an optional app fork. No optimizer dependency
on that fork. No new local deletion authorization or app change here.

## Executable characterization

Extend the real opt-in reuse E2E: after actual B duplicate and cold index
recovery, stock sync still supplies A and B plus native custom metadata,
but no C remote checksum; native C bulk check still accepts. ACK the real
stream. After a later explicit Keep upload creates C, incremental sync
supplies its actual native ID and checksum, not a synthetic alias. This
is a headless protocol test, not Android/iOS database or cleanup execution.
