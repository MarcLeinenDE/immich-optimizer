#!/usr/bin/env python3
"""Isolated geometry/resampling test; not a Q80/JXL or metadata acceptance test."""
import hashlib
import math
from pathlib import Path
import random
import subprocess
import tempfile

HELPER = Path(__file__).with_name("profile-photo-16mp-geometry.sh")


def run(w, h):
    return subprocess.run(["sh", str(HELPER), str(w), str(h)], capture_output=True, text=True)


def geometry(w, h):
    result = run(w, h)
    assert result.returncode == 0, (w, h, result.stderr)
    x, y = map(int, result.stdout.strip().split("x"))
    assert 1 <= x <= w and 1 <= y <= h and x*y <= 16_000_000
    scale = min(1, math.sqrt(16_000_000/(w*h)))
    assert abs(x-w*scale) < 1.000001 and abs(y-h*scale) < 1.000001
    if w*h <= 16_000_000:
        assert (x, y) == (w, h)
    return x, y


def ffmpeg(*args):
    subprocess.run(["ffmpeg", "-hide_banner", "-nostdin", "-v", "error", "-filter_threads", "2", *args], check=True)


def dims(path):
    value = subprocess.check_output(["ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=p=0:s=x", str(path)], text=True)
    return tuple(map(int, value.strip().split("x")))


def main():
    cases = [(6000, 4000), (4000, 6000), (4000, 4000), (4001, 4000), (4032, 3024), (3024, 4032), (8000, 2000), (12000, 3000), (5001, 3333), (3333, 5001), (65535, 65535), (65535, 245), (1, 65535), (65535, 1)]
    for w, h in cases:
        x, y = geometry(w, h)
        assert geometry(h, w) == (y, x)
        print(f"GEOMETRY {w}x{h} -> {x}x{y} ({x*y})")
    rng = random.Random(108)
    for _ in range(500):
        geometry(rng.randint(1, 65535), rng.randint(1, 65535))
    invalid = [(0, 1), (-1, 1), (65536, 1), ("nan", 1), ("1.5", 1), ("1e3", 1), ("1 2", 1), ("", 1), (r"1\062", 1), (1, 0)]
    for w, h in invalid:
        result = run(w, h)
        assert result.returncode == 2 and not result.stdout
    print("GEOMETRY_PASS explicit=14 swapped=14 seeded=500 invalid=10")
    with tempfile.TemporaryDirectory() as work:
        for w, h in [(6000, 4000), (4000, 6000), (4032, 3024), (5001, 3333)]:
            src = Path(work)/"source.jpg"
            out = Path(work)/"resized.png"
            ffmpeg("-y", "-f", "lavfi", "-i", f"testsrc=size={w}x{h}:rate=1", "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "3", "-pix_fmt", "yuvj444p", "-threads", "1", str(src))
            before = hashlib.sha256(src.read_bytes()).digest()
            assert dims(src) == (w, h)
            x, y = geometry(w, h)
            if (x, y) != (w, h):
                ffmpeg("-y", "-i", str(src), "-vf", f"scale={x}:{y}:flags=lanczos,format=rgb24", "-frames:v", "1", "-threads", "1", str(out))
                assert dims(out) == (x, y)
                ffmpeg("-xerror", "-i", str(out), "-f", "null", "-")
            assert hashlib.sha256(src.read_bytes()).digest() == before
            print(f"RESAMPLE_PASS {w}x{h} -> {x}x{y} source_sha256=unchanged")
    print("GEOMETRY_ONLY_COMPLETE: no JPEG XL, metadata, Immich or production acceptance")


if __name__ == "__main__":
    main()
