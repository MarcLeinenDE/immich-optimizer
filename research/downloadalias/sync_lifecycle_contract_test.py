"""Pinned-source SQL characterization, not an Android/iOS device test.

Execute the official backup count SQL verbatim. Reproduce the relevant
Drift join predicates for cleanup and remote delete selection on a minimal
SQLite fixture. No device, media, credentials or deletion APIs are used.
"""
import argparse
from pathlib import Path
import re
import sqlite3
import unittest

BACKUP_SQL = ""
SELECTED = 1  # Synthetic enum values; queries use bound values consistently.
EXCLUDED = 2


def check_source(root):
    mobile = root / "mobile/lib"
    backup = (mobile / "infrastructure/repositories/backup.repository.dart").read_text()
    local = (mobile / "infrastructure/repositories/local_asset.repository.dart").read_text()
    sync = (mobile / "domain/services/sync_stream.service.dart").read_text()
    repo = (mobile / "infrastructure/repositories/sync_stream.repository.dart").read_text()
    # Fail on source contract drift instead of silently modeling a new app.
    count = backup.split("getAllCounts(String userId)", 1)[1]
    sql = re.search(r"const sql = '''(.*?)''';", count, re.S).group(1)
    assert "lae.checksum = rae.checksum AND rae.owner_id = ?1" in sql
    candidates = backup.split("getCandidates(String userId", 1)[1]
    assert "_db.remoteAssetEntity.checksum.equalsExp(lae.checksum) & _db.remoteAssetEntity.ownerId.equals(userId)" in candidates
    delete = local.split("getAssetsFromBackupAlbums(Iterable<String> remoteIds)", 1)[1].split("getRemovalCandidates(", 1)[0]
    for needle in (
        "_db.localAssetEntity.checksum.equalsExp(_db.remoteAssetEntity.checksum)",
        "_db.localAlbumEntity.backupSelection.equalsValue(BackupSelection.selected)",
        "_db.remoteAssetEntity.id.isIn(slice)",
    ):
        assert needle in delete, needle
    cleanup = local.split("getRemovalCandidates(", 1)[1].split("Future<void> reconcileHashesFromCloudId", 1)[0]
    for needle in (
        "_db.localAssetEntity.checksum.equalsExp(_db.remoteAssetEntity.checksum)",
        "_db.remoteAssetEntity.ownerId.equals(userId)",
        "_db.remoteAssetEntity.deletedAt.isNull()",
        "if (keepFavorites)",
        "_db.remoteAssetEntity.isFavorite.equals(false)",
    ):
        assert needle in cleanup, needle
    assert "remoteAssetEntity.visibility" not in cleanup
    assert "remoteAssetEntity.libraryId" not in cleanup
    case = sync.split("case SyncEntityType.assetDeleteV1:", 1)[1].split("case SyncEntityType.assetExifV1:", 1)[0]
    assert "CurrentPlatform.isAndroid && Store.get(StoreKey.manageLocalMediaAndroid, false)" in case
    assert case.index("await _syncAssetDeletion") < case.index("deleteAssetsV1(remoteSyncAssets)")
    assert "_localAssetRepository.getAssetsFromBackupAlbums(remoteIds)" in sync
    assert "_assetMediaRepository.deleteAll(localIds)" in sync
    deletion = sync.split("Future<void> _syncAssetDeletion(", 1)[1]
    assert "hasManageMediaPermission()" in deletion
    assert "await _handleRemoteDeleted(remoteIds)" in deletion
    trash = sync.split("case SyncEntityType.assetV2:", 1)[1].split("case SyncEntityType.assetDeleteV1:", 1)[0]
    assert "await _syncStreamRepository.updateAssetsV2" in trash
    assert "await _syncAssetTrashStatus(remoteSyncAssets.where((e) => e.deletedAt != null)" in trash
    # ID and checksum are inserted from the stream into the same remote table.
    update = repo.split("Future<void> updateAssetsV2(", 1)[1].split("Future<void>", 1)[0]
    assert "checksum: Value(asset.checksum)" in update
    assert "id: Value(asset.id)" in update
    return sql


class LifecycleContract(unittest.TestCase):
    def setUp(self):
        self.db = sqlite3.connect(":memory:")
        self.addCleanup(self.db.close)
        self.db.executescript("""
        CREATE TABLE local_asset_entity(id TEXT PRIMARY KEY, checksum TEXT,
            created_at INTEGER, is_favorite INTEGER);
        CREATE TABLE remote_asset_entity(id TEXT PRIMARY KEY, checksum TEXT,
            owner_id TEXT, deleted_at INTEGER, visibility TEXT, library_id TEXT,
            is_favorite INTEGER);
        CREATE TABLE local_album_entity(id TEXT PRIMARY KEY, backup_selection INTEGER);
        CREATE TABLE local_album_asset_entity(album_id TEXT, asset_id TEXT);
        INSERT INTO local_asset_entity VALUES ('local-A','A',1,0),('local-C','C',1,0);
        INSERT INTO remote_asset_entity VALUES
            ('real-B','B','owner',NULL,'timeline',NULL,0),
            ('alias-A','A','owner',NULL,'hidden','optimizer',0);
        """)
        self.db.execute("INSERT INTO local_album_entity VALUES (?,?)", ("selected", SELECTED))
        self.db.executemany("INSERT INTO local_album_asset_entity VALUES (?,?)",
                            [("selected", "local-A"), ("selected", "local-C")])

    def add_c(self, favorite=0, deleted=None):
        self.db.execute("INSERT INTO remote_asset_entity VALUES (?,?,?,?,?,?,?)",
                        ("alias-C", "C", "owner", deleted, "hidden", "optimizer", favorite))

    def counts(self):
        return self.db.execute(BACKUP_SQL, ("owner", SELECTED, EXCLUDED)).fetchone()

    def cleanup(self, keep_favorites):
        # Equivalent relevant Drift predicates, with cutoff satisfied, no
        # shared/kept albums and no media-type exclusion in this fixture.
        return {r[0] for r in self.db.execute("""
          SELECT l.id FROM local_asset_entity l
          JOIN remote_asset_entity r ON l.checksum=r.checksum
          WHERE r.owner_id=? AND r.deleted_at IS NULL AND l.created_at<=?
          AND (?=0 OR (l.is_favorite=0 AND r.is_favorite=0))
        """, ("owner", 2, int(keep_favorites)))}

    def delete_selection(self, remote_id):
        # Equivalent getAssetsFromBackupAlbums join, called BEFORE remote
        # row deletion by the Android manage-local-media branch.
        return {r[0] for r in self.db.execute("""
          SELECT l.id FROM local_album_asset_entity a
          JOIN local_album_entity al ON a.album_id=al.id
          JOIN local_asset_entity l ON a.asset_id=l.id
          JOIN remote_asset_entity r ON l.checksum=r.checksum
          WHERE al.backup_selection=? AND r.id=?
        """, (SELECTED, remote_id))}

    def test_backup_only_cannot_be_expressed_by_hidden_or_favorite(self):
        self.assertEqual(self.counts(), (2, 0, 1))
        self.add_c(favorite=1)
        self.assertEqual(self.counts(), (2, 0, 0))
        self.assertNotIn("local-C", self.cleanup(True))
        self.assertIn("local-C", self.cleanup(False))
        print("active hidden C matches backup and cleanup when keepFavorites is off")

    def test_metadata_revocation_delete_selects_local_copy(self):
        self.add_c()
        # A local revocation is NOT a native asset deletion, yet emitting
        # AssetDeleteV1 for that alias invokes the same app branch.
        self.assertEqual(self.delete_selection("alias-C"), {"local-C"})
        self.assertEqual(self.delete_selection("alias-A"), {"local-A"})
        self.assertEqual(self.delete_selection("real-B"), set())
        # Actual deletion of a remote DB row occurs after this selection.
        self.db.execute("DELETE FROM remote_asset_entity WHERE id='alias-C'")
        self.assertEqual(self.delete_selection("alias-C"), set())
        self.assertEqual(self.counts(), (2, 0, 1))
        print("alias revocation AssetDeleteV1 selects local C before remote row deletion")

    def test_fake_trash_is_not_a_safe_backup_only_flag(self):
        self.add_c(deleted=2)
        self.assertEqual(self.counts(), (2, 0, 0))
        self.assertNotIn("local-C", self.cleanup(False))
        self.assertEqual(self.delete_selection("alias-C"), {"local-C"})
        print("trashed C is still matched for backup and selected by remote trash handler")

    def test_native_c_can_coexist_with_hidden_c(self):
        self.add_c()
        self.db.execute("INSERT INTO remote_asset_entity VALUES "
                        "('native-C','C','owner',NULL,'timeline',NULL,0)")
        # The verbatim COUNT(*) join counts C twice. A future alias protocol
        # needs collision/retirement behavior, not just another UUID slot.
        self.assertEqual(self.counts(), (3, 0, 0))
        self.assertEqual(self.delete_selection("alias-C"), {"local-C"})
        print("native C plus hidden C duplicates the official backup count")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--immich-source", type=Path, required=True)
    args = parser.parse_args()
    BACKUP_SQL = check_source(args.immich_source)
    unittest.main(argv=[__file__], verbosity=2)
