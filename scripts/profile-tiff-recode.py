"""Research-only narrow TIFF recoder. Not a general TIFF validator."""
import pathlib
import random
import subprocess
import sys
import tempfile

from PIL import Image, TiffImagePlugin
from tiff_pilot import fingerprint, LAYOUT

# Classic, ordinary strip-based RGB TIFF only. Exclude unknown and nested
# directory pointers, proprietary tags, JPEG compression, tiles and RAW.
TAGS = {254, 256, 257, 258, 262, 266, 269, 270, 271, 272, 274, 277,
        282, 283, 284, 285, 286, 287, 296, 297, 305, 306, 315, 316,
        33432, 34675} | LAYOUT
MAX_BYTES = 32 * 1024 * 1024
MAX_PIXELS = 10_000_000


def ordinary(path):
    if path.stat().st_size > MAX_BYTES:
        return False
    with path.open("rb") as f:
        if f.read(4) not in (b"II*\x00", b"MM\x00*"):
            return False
    with Image.open(path) as im:
        if im.format != "TIFF" or not 1 <= im.n_frames <= 16:
            return False
        pixels = 0
        for i in range(im.n_frames):
            im.seek(i)
            tags = im.tag_v2
            pixels += im.width * im.height
            if (pixels > MAX_PIXELS or im.mode != "RGB"
                or set(tags) - TAGS or set(tags) & {322, 323, 324, 325}
                or tags.get(262) != 2 or tags.get(258) != (8, 8, 8)
                or tags.get(277) != 3 or tags.get(284, 1) != 1
                or tags.get(274, 1) != 1 or tags.get(259) not in (1, 5, 8, 32946)):
                return False
    return True


def recode(src, dst):
    if not ordinary(src):
        print("TIFF_RECODE bypass=unsupported", flush=True)
        return 2
    baseline = fingerprint(src)
    with tempfile.TemporaryDirectory() as tmp:
        candidate = pathlib.Path(tmp) / "candidate.tif"
        p = subprocess.run(["tiffcp", "-c", "zip", str(src), str(candidate)],
                           capture_output=True, text=True, timeout=60)
        if p.returncode or p.stderr.strip() or not candidate.exists():
            print("TIFF_RECODE bypass=tool_warning_or_failure", flush=True)
            return 2
        if not ordinary(candidate) or fingerprint(candidate) != baseline:
            print("TIFF_RECODE bypass=preservation", flush=True)
            return 2
        if candidate.stat().st_size >= src.stat().st_size:
            print("TIFF_RECODE bypass=no_gain", flush=True)
            return 2
        dst.write_bytes(candidate.read_bytes())
        return 0


def fixtures(out):
    width, height = 512, 384
    gradient = Image.frombytes("RGB", (width, height), bytes(
        v for y in range(height) for x in range(width)
        for v in (x // 2, y // 2, (x + y) // 4)))
    scan = Image.new("RGB", (width, height), (32, 64, 128))
    noise = Image.frombytes("RGB", (width, height),
                            random.Random(42).randbytes(width * height * 3))
    tags = TiffImagePlugin.ImageFileDirectory_v2()
    tags[270] = "Three distinct synthetic pages"
    tags[306] = "2026:12:12 00:00:00"
    tags[315] = "Synthetic fixture"
    gradient.save(out / "plain.tif", save_all=True, append_images=[scan, noise],
                  compression="raw", dpi=(300, 300), tiffinfo=tags)
    tags[65000] = "Unknown private tag"
    gradient.save(out / "private.tif", save_all=True, append_images=[scan, noise],
                  compression="raw", dpi=(300, 300), tiffinfo=tags)
    assert ordinary(out / "plain.tif")
    assert not ordinary(out / "private.tif")
    assert all(65000 in p[3] for p in fingerprint(out / "private.tif"))
    # Repack the positive control. The resulting input must have no further
    # accepted reduction with the same encoder; verify rather than assume.
    assert recode(out / "plain.tif", out / "packed.tif") == 0
    assert recode(out / "packed.tif", out / "unexpected.tif") == 2
    assert not (out / "unexpected.tif").exists()


if __name__ == "__main__":
    mode, *args = sys.argv[1:]
    paths = [pathlib.Path(a) for a in args]
    if mode == "fixtures":
        fixtures(*paths)
    elif mode == "verify":
        a, b = paths
        assert fingerprint(a) == fingerprint(b), "page/pixel/semantic tag mismatch"
        print(f"TIFF_VERIFY pages={len(fingerprint(a))} exact=True", flush=True)
    elif mode == "recode":
        sys.exit(recode(*paths))
    else:
        sys.exit(2)
