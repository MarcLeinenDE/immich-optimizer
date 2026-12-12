"""Add Spherical Video V1 metadata to ONE pinned Google VR sample.

Not a general MP4 editor. The pinned clip has mdat before its final moov
and one video track. Adding the box inside that track leaves sample offsets
and compressed picture data unchanged. See Google spatial-media V1 spec:
https://github.com/google/spatial-media/blob/2308497c39bb604a7c3ba56ac17e302f2b1b6a96/docs/spherical-video-rfc.md
"""
import hashlib
import pathlib
import struct
import sys

SOURCE_BLOB = "9f4791aa6cbece02a0d9ddc647f1d584eba50b75"
UUID = bytes.fromhex("ffcc8263f8554a938814587a02521fdd")
XML = (
    '<?xml version="1.0"?>'
    '<rdf:SphericalVideo xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" '
    'xmlns:GSpherical="http://ns.google.com/videos/1.0/spherical/">'
    '<GSpherical:Spherical>true</GSpherical:Spherical>'
    '<GSpherical:Stitched>true</GSpherical:Stitched>'
    '<GSpherical:ProjectionType>equirectangular</GSpherical:ProjectionType>'
    '</rdf:SphericalVideo>'
).encode("utf-8")


def boxes(data, start, end):
    result = []
    pos = start
    while pos < end:
        assert end - pos >= 8
        size, typ = struct.unpack_from(">I4s", data, pos)
        assert 8 <= size <= end - pos, "unexpected box structure"
        result.append((typ, pos, size))
        pos += size
    assert pos == end
    return result


def main():
    source, dest = map(pathlib.Path, sys.argv[1:])
    original = source.read_bytes()
    blob = hashlib.sha1(f"blob {len(original)}\0".encode() + original).hexdigest()
    assert blob == SOURCE_BLOB and len(original) == 466796
    assert not dest.exists() and UUID not in original and b"GSpherical" not in original
    top = boxes(original, 0, len(original))
    assert top == [(b"ftyp", 0, 32), (b"free", 32, 8),
                   (b"mdat", 40, 463121), (b"moov", 463161, 3635)]
    _, moov, moov_size = top[-1]
    children = boxes(original, moov + 8, moov + moov_size)
    tracks = [(p, s) for typ, p, s in children if typ == b"trak"]
    assert tracks == [(463301, 3399)]
    track, track_size = tracks[0]
    media = [(p, s) for typ, p, s in boxes(original, track + 8, track + track_size)
             if typ == b"mdia"]
    assert len(media) == 1
    mp, ms = media[0]
    handlers = [p for typ, p, s in boxes(original, mp + 8, mp + ms) if typ == b"hdlr" and s >= 20]
    assert len(handlers) == 1 and original[handlers[0]+16:handlers[0]+20] == b"vide"
    payload = UUID + XML
    box = struct.pack(">I4s", len(payload) + 8, b"uuid") + payload
    insertion = track + track_size
    result = bytearray(original[:insertion] + box + original[insertion:])
    struct.pack_into(">I", result, moov, moov_size + len(box))
    struct.pack_into(">I", result, track, track_size + len(box))
    assert result[:moov] == original[:moov]
    assert boxes(result, 0, len(result))[-1] == (b"moov", moov, moov_size + len(box))
    assert boxes(result, track + 8, track + track_size + len(box))[-1] == (b"uuid", insertion, len(box))
    restored = bytearray(result[:insertion] + result[insertion+len(box):])
    struct.pack_into(">I", restored, moov, moov_size)
    struct.pack_into(">I", restored, track, track_size)
    assert restored == original
    dest.write_bytes(result)
    assert source.read_bytes() == original
    print(f"SPHERE_FIXTURE source={len(original)} derived={len(result)} mdat_unchanged=true metadata=V1")


if __name__ == "__main__":
    main()
