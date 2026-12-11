# How app sync works

This page explains what the proxy does so that [the mobile app](proxy.md#the-mobile-app) counts converted photos as backed up. You do not need it to use the proxy; it is here for when you want to know what happens, or have to find out why something does not.

## The problem

The mobile app keeps its own list of what is on the server, which Immich fills through a "sync". A photo on the phone counts as backed up when that list has an entry with the same checksum as the photo's file.

A converted photo is another file, with another checksum. The list has the converted one; the phone has the original. They never match, so the app uploads the photo again every time it looks for things to back up.

## What the proxy adds

Every converted asset carries a [marker](marker.md) in Immich, and the marker holds the checksum of the original. The marker is part of the same sync.

When a marker passes through the proxy on its way to the app, the proxy adds one more entry to what the app receives: a **hidden entry** with the original's checksum. The app finds its match and stops uploading the photo.

The hidden entry:

- **is never shown.** It is marked hidden, and as belonging to a library of its own, so it can sit next to an original that is still in Immich's trash.
- **does not replace anything.** The converted asset's own entry reaches the app unchanged.
- **carries cleanup metadata.** Its favorite flag follows the real asset when known (an unknown state is treated conservatively as favorite); its EXIF byte size describes the original recorded by the optimizer marker, not the converted file. The real asset keeps its own EXIF and size. Older cached aliases may need a fresh app sync (log out and back in) to receive updated metadata. The size is an estimate based on matching original bytes, not a measurement of filesystem blocks or space already reclaimed from the device trash.
- **exists only on the phone.** Nothing is added to Immich, and the proxy keeps no list either: it works each entry out from the marker Immich sends, every time. Its id is the converted asset's id with one character changed, so each can be found from the other.
- **stands in for the converted photo.** If the app ever asks for a hidden entry, for a thumbnail say, the proxy answers with the converted photo.

## Keeping it in step

- **Right after an upload.** Immich tells the app about a finished upload over a live connection (a websocket), not through the sync. The proxy adds the hidden entry there too, so the app counts the photo as backed up at once.
- **Trash and restore.** These change the asset, not its marker, so no marker passes by. For each asset the app is told about, the proxy therefore asks Immich whether it has a marker, and sends the hidden entry along in the same state: in the trash when the asset is, out of it when the asset is restored.
- **A marker that passes by alone.** The optimizer sometimes writes a marker again without the asset changing (the same original was uploaded once more, a replacement was completed). The marker says nothing about the trash, so the proxy asks Immich whether the asset is there before it sends the hidden entry. If Immich gives no answer, it sends none: an entry saying "not in the trash" for an asset that is there would make the app count a photo as safely backed up.
- **Deleting for good**, or removing the marker, deletes the hidden entry from the phone as well.
- **A phone that synced without the proxy**, or with an earlier version of it, has no hidden entries, and Immich has no reason to send those markers again. Such a phone uploads a photo once more. The proxy finds the conversion already in Immich, stores nothing new, and writes the marker again unchanged, which makes Immich send it out. The hidden entry arrives with the next sync.
- **Assets converted by library mode** carry the same marker, so all of this applies to them.

Two kinds of marker get no hidden entry: one on an original that library mode kept as it is (its own entry already has the right checksum), and one on a replacement library mode has not finished.

## Requests that name a hidden entry

The app finds "its" server asset for a photo through the checksum, which leads it to the hidden entry. Two things it then does name that entry in a request:

- **The iOS app records each photo's iCloud id** on the asset, for many assets in one request, each time it starts, for every asset that has no record yet. The proxy gives each hidden entry a copy of its asset's record in the sync, so the app has nothing to send for it. Should a request name a hidden entry anyway, the proxy takes it out: Immich would refuse the whole request over one id it does not know.
- **After a photo is edited on the phone** and uploaded again, the app stacks the new upload on the earlier one. The proxy puts the converted asset in the hidden entry's place, which is what the app means.

In the address of a request, a hidden id is replaced by the real one in the same way.

## What it costs

- **One more request to Immich per asset the app is told about**, to read its marker. In a sync with thousands of changes the proxy does this for the first 200 assets that are not in the trash; the others get their hidden entry from their marker, as usual. Trashed assets and assets explicitly marked favorite are not subject to that ordinary lookup limit, so their cleanup protection can be updated. A marker whose asset was not in the same sync costs one request too, to learn whether the asset is in the trash.
- **The live connection is not compressed.** The proxy has to read the messages on it, so it asks Immich to send them as they are.
- **The app's acknowledgements are edited.** The app confirms every entry it received to Immich. The proxy removes the ones for hidden entries on the way, because Immich has never heard of them.

## What can go wrong

- **Android remote deletion sync is experimental.** We recommend leaving "Sync remote deletions" disabled, including when using the retirement-sync experiment. This is a recommendation, not an enforced restriction: the app setting remains available. The official v3.4.2 app can move an edited but not yet reindexed local file to device trash when the old server version is trashed, with or without the optimizer. The proxy cannot verify bytes that have not been reported by the phone. See [Library mode](library.md#before-you-start). The known limitation is retained as an explicit opt-in diagnostic (`E2E_M12_REPRODUCE=1`), not a repeatedly failing ordinary CI case.

- **A restored Android photo can be uploaded again after permanent server deletion.** With experimental remote deletion enabled in v3.4.2, both direct Immich and optimizer-backed tests restored the local file before its selected backup-album association had been recreated. The following permanent server delete removed the remote row (and alias, where present) but left the local file active. The association then reappeared and the phone uploaded the original again. This is a reproduced native client limitation, not a confirmed failure of conversion or a guarantee about every possible restore sequence. Keep remote deletion sync off; remove local copies deliberately only when appropriate, or stop backing up the relevant local file before deleting its server copy if you do not want it uploaded again. The failing comparative diagnostic is available with `E2E_M06_REPRODUCE=1`; ordinary CI retains the successful technical retirement and intentional trash/restore checks.

- **Retired originals can still trigger local trash reconciliation.** The retirement-sync experiment reclassifies verified technical retirement stream events, but the official Android v3.4.2 app also independently checks its local database at startup. A server original in the trash and an active checksum alias for its converted replacement can both match the same local file. The app's local trash query accepts the trashed match even when an active match exists. In a native emulator test, restoring and retrashing the redundant original initially preserved the local file; restarting the app then moved it to the device trash while the converted backup was still active. This interaction with the optimizer's alias representation (M08) remains unresolved; it is not the same as the independently reproduced native limitations above. No permanent destruction or successful recovery was established. Do not rely on the experimental retirement stream as complete protection from local deletion. The Android regression retains this failing check. We do not remove the app's remote deletion setting.

- **Immich changes the format** of the sync or of the live messages. The proxy passes on unchanged whatever it does not recognise, so the app would stop receiving hidden entries and go back to uploading. Nothing in Immich is affected.
- **The app reaches Immich some other way** for part of its traffic. A sync that does not go through the proxy carries no hidden entries.
- **The phone stops going through the proxy.** Hidden entries stay on it until the app syncs from scratch: log out and in again.

## What it is tested with

The [end-to-end tests](development.md) drive the real Immich apps (v3.4.2) through the proxy and read the app's own database to see what it considers backed up:

- **Android**, in an emulator, on every push: a backup with photos, a motion photo and a video, trash, restore and permanent deletion, library mode converting photos the phone still has, and what the app does when the proxy answers with an error.
- **iOS**, in Xcode's simulator, run by hand on a Mac: the same backup, trash, restore and deletion, plus the iCloud records above, a Live Photo (the photo converted, still paired with its video), and a photo edited in the Photos app.

Against a real Immich without a phone, they also cover a phone that had synced before, and the requests above.

Not run on iOS: **uploads in the background.** iOS starts the app's background task when it chooses, and the simulator only does it on demand through the debugger. The background task uses the same upload and the same check for what is backed up as the app in front, and names the file in a separate form field, which the proxy reads. RAW+JPEG pairs and burst photos are not in the test either; what the app uploads for those is up to iOS, with or without the proxy.
