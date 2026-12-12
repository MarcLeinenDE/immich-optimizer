"""Research only: TIFF lossless recoding, with conservative per-IFD gates."""
import hashlib
import pathlib
import random
import subprocess
import tempfile

from PIL import Image, ImageCms, TiffImagePlugin

# Physical storage layout only, not dimensions, samples, photometric model,
# resolution, orientation or semantic metadata. Unknown tags are not exempt.
LAYOUT = {259, 273, 278, 279, 317, 322, 323, 324, 325}


def fingerprint(path):
    pages = []
    with Image.open(path) as im:
        for i in range(im.n_frames):
            im.seek(i)
            im.load()
            tags = {k: v for k, v in im.tag_v2.items() if k not in LAYOUT}
            pages.append((im.size, im.mode, hashlib.sha256(im.tobytes()).hexdigest(), tags))
    return pages


def run():
    with tempfile.TemporaryDirectory() as tmp:
        root = pathlib.Path(tmp)
        width, height = 512, 384
        gradient = Image.frombytes("RGB", (width, height), bytes(
            value for y in range(height) for x in range(width)
            for value in (x // 2, y // 2, (x + y) // 4)
        ))
        scan = Image.frombytes("RGB", (width, height), bytes(
            40 if y // 18 % 2 == 0 and 30 < x < 480 else 245
            for y in range(height) for x in range(width) for _ in range(3)
        ))
        rng = random.Random(42)
        noise = Image.frombytes("RGB", (width, height), rng.randbytes(width * height * 3))
        tags = TiffImagePlugin.ImageFileDirectory_v2()
        tags[270] = "TIFF research pilot"
        tags[306] = "2026:12:12 00:00:00"
        tags[315] = "Synthetic fixture"
        tags[65000] = "Unknown private tag: do not silently discard"
        icc = ImageCms.ImageCmsProfile(ImageCms.createProfile("sRGB")).tobytes()
        cases = [
            ("plain", gradient, [scan, noise], {"compression": "raw", "dpi": (300, 300)}),
            ("rich", gradient, [scan, noise], {"compression": "raw", "dpi": (300, 300), "tiffinfo": tags, "icc_profile": icc}),
            ("already_zip", gradient, [scan, noise], {"compression": "tiff_adobe_deflate", "dpi": (300, 300)}),
        ]
        accepted_plain = 0
        for name, first, rest, options in cases:
            source = root / (name + ".tif")
            first.save(source, save_all=True, append_images=rest, **options)
            original = source.read_bytes()
            baseline = fingerprint(source)
            assert len(baseline) == 3
            if name == "rich":
                assert any(65000 in page[3] and 34675 in page[3] for page in baseline)
            for codec in ("lzw", "zip"):
                output = root / (name + "-" + codec + ".tif")
                proc = subprocess.run(["tiffcp", "-c", codec, str(source), str(output)],
                                      capture_output=True, text=True, timeout=60)
                assert source.read_bytes() == original
                if proc.returncode != 0 or not output.exists():
                    print(f"TIFF_PILOT case={name} codec={codec} rejected=tool_error stderr={proc.stderr!r}", flush=True)
                    continue
                result = fingerprint(output)
                pages_equal = len(result) == len(baseline)
                pixels_equal = pages_equal and all(a[:3] == b[:3] for a, b in zip(baseline, result))
                # Compare every source semantic tag, not merely a chosen list.
                # Extra decoder defaults are reported separately for review.
                changed = [{k: (a[3].get(k), b[3].get(k)) for k in a[3] if a[3].get(k) != b[3].get(k)}
                           for a, b in zip(baseline, result)]
                extra = [sorted(set(b[3]) - set(a[3])) for a, b in zip(baseline, result)]
                metadata_equal = pages_equal and not any(changed)
                size = output.stat().st_size
                # Warnings, extra semantic tags or any loss trigger rejection.
                accept = pixels_equal and metadata_equal and not any(extra) and not proc.stderr.strip() and size < len(original)
                print(f"TIFF_PILOT case={name} codec={codec} input={len(original)} output={size} pages={len(result)} pixels={pixels_equal} metadata={metadata_equal} changed_tags={[sorted(x) for x in changed]} extra_tags={extra} accepted={accept} stderr={proc.stderr!r}", flush=True)
                if name == "plain" and accept:
                    accepted_plain += 1
                if name == "rich" and any(65000 not in p[3] for p in result):
                    assert not accept, "private tag loss must be rejected"
        assert accepted_plain, "no safe smaller result even for the simple control"


if __name__ == "__main__":
    run()
