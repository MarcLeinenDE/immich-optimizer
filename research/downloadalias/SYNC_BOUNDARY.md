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

## Additional native lifecycle constraint (source characterization)

The [official stream service, lines 207-226](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/domain/services/sync_stream.service.dart#L207-L226)
applies remote trash and deletion events to local Android media when
manageLocalMediaAndroid is enabled. For deletion it calls the local-media
handler BEFORE deleting the remote database row. The
[handler, lines 507-560](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/domain/services/sync_stream.service.dart#L507-L560)
checks MANAGE_MEDIA permission and selects local files from selected backup
albums via [getAssetsFromBackupAlbums, lines 122-159](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/infrastructure/repositories/local_asset.repository.dart#L122-L159).
Selection joins the local and remote checksums and the given remote ID;
it does not distinguish an optimizer-generated hidden identity from an
ordinary asset. The selected files are passed to deleteAll (moving to
local trash). Android permission/setting and album selection are required;
this is not a claim that every device performs deletion.

Consequently, a synthetic AssetDeleteV1 used merely to withdraw a C alias
after hint invalidation, key loss, configuration change or native C creation
can have an unintended local-media effect. Actual user-directed native
asset deletion is a different event. A false trash flag also participates
in that handler. Favoriting a hidden row protects cleanup only with the
keepFavorites option. The official backup count uses COUNT(*) over a join:
a later real C coexisting with synthetic C can duplicate counts.

The existing A ID transformation is one-to-one (RFC UUID variant 8..b to
c..f), and stock reverse routing/JSON filtering/EXIF/iCloud/websocket logic
assumes one alias. A second reserved variant range could support a fixed
additional slot, but would not solve revocation, multiple downloads, native
C collision, or media-management semantics. Arbitrary digest-derived IDs
also need a durable reverse map and reliable retirement after restart.
Do not enable any new hidden C slot merely on that basis. Do not misuse
partner-delete events or fabricate a checksum/trash state to avoid the
native handler. A signed relation would establish provenance, not solve
this client semantics boundary.

The new source-contract test checks exact pinned Dart source predicates and
executes the original backup count SQL against SQLite; cleanup and local
trash selection are equivalent minimal SQL fixtures. No actual app, Drift
DB, Android permission, or OS media deletion is executed. This is a concrete
constraint on an all-settings-compatible stock C projection, not a proof
that every possible stock-compatible approach is impossible. Keep native
reuse separate, default off and functional without a fork; document a
potential optional client distinction between verified derivative backup
recognition and alias withdrawal versus real asset deletion. Do not start
the app fork here.

## Disposition of other native sync mechanisms

At the pinned official app revision, custom AssetMetadataV1 is not an alias
store: updateAssetsMetadataV1/deleteAssetsMetadataV1 in
[sync_stream.repository.dart L392-431](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/infrastructure/repositories/sync_stream.repository.dart#L392-L431)
only handle the mobile-app cloud ID key. Do not misuse that key for checksums.
SyncCompleteV1 is a no-op, pruning is commented out; SyncResetV1 calls reset
and clears remote tables, including linked album relationships, not just one
alias ([service L287-297](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/domain/services/sync_stream.service.dart#L287-L297),
[repository L47-94](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/mobile/lib/infrastructure/repositories/sync_stream.repository.dart#L47-L94)).
Native reset ACK is session-scoped and resets progress
([server L113-125, L166-184](https://github.com/immich-app/immich/blob/b6b4b80df113656bfa4872cab31c7319e89438a9/server/src/services/sync.service.ts#L113-L125)).
A full reset is not a suitable routine per-alias revocation, and cannot
revoke offline devices immediately. Websocket ready/edit upserts still use
the same remote asset table; partner-delete represents a different native
event. No fake partner, checksum, trash, cloud ID or reset injection.

For this development phase, defer durable C mobile recognition and its
cleanup/withdrawal semantics as a separate optional app study. This is a
bounded design decision based on F222/F223, not a proof of universal
impossibility. Server-side reuse remains separately optional, works with the
official app and does not guarantee suppression of recurring phone uploads.
Exact stored-byte download or lossless reconstruction of the original are
stock-compatible alternatives when the client supports the resulting file.
No change to the original A/B sync logic, no fork required or started.
