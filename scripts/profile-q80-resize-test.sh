#!/bin/sh
# Synthetic encoder-level pilot. Run only inside the disposable optimizer image.
set -eu
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
cjxl --version
djxl --version
exiftool -ver
ffmpeg -version | sed -n '1p'
fixture() {
  ffmpeg -hide_banner -nostdin -v error -filter_threads 2 -f lavfi \
    -i "testsrc=size=$1:rate=1,drawgrid=w=16:h=16:t=1:c=white@0.18" \
    -frames:v 1 -c:v mjpeg -q:v 2 -pix_fmt yuvj444p -threads 1 "$2"
  # FFmpeg writes a JPEG COM encoder-identification tag (Lavc...). The
  # ordinary synthetic controls intentionally have no unreviewed comment.
  # Remove it only from this generated test fixture, never from user input.
  exiftool -overwrite_original -Comment= "$2"
  [ -z "$(exiftool -s3 -Comment "$2")" ]
}
fixture 6000x4000 tagged.jpg
exiftool -overwrite_original -Make=PilotCamera -Model=PilotModel \
  '-DateTimeOriginal=2020:06:07 08:09:10' -OffsetTimeOriginal=+02:00 \
  -GPSLatitude=12.3456 -GPSLatitudeRef=N -GPSLongitude=23.4567 -GPSLongitudeRef=E \
  -Orientation#=1 -ColorSpace#=1 -ExifImageWidth=6000 -ExifImageHeight=4000 \
  '-XMP-dc:Description=Resize pilot description' -XMP-xmp:Rating=4 tagged.jpg
fixture 4000x6000 portrait.jpg
fixture 4032x3024 small.jpg
cp tagged.jpg rotated.jpg
exiftool -overwrite_original -Orientation#=6 rotated.jpg
cp tagged.jpg panorama.jpg
exiftool -overwrite_original -XMP-GPano:ProjectionType=equirectangular panorama.jpg
cp tagged.jpg unknown.jpg
exiftool -overwrite_original '-XMP-dc:Creator=Unreviewed creator field' unknown.jpg
# Synthetic sRGB ICC generated with LittleCMS via Pillow; no user data.
printf '%s' 'AAACTGxjbXMEQAAAbW50clJHQiBYWVogB+oADAANAA4ANAAVYWNzcEFQUEwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAPbWAAEAAAAA0y1sY21zAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAALZGVzYwAAAQgAAAA2Y3BydAAAAUAAAABMd3RwdAAAAYwAAAAUY2hhZAAAAaAAAAAsclhZWgAAAcwAAAAUYlhZWgAAAeAAAAAUZ1hZWgAAAfQAAAAUclRSQwAAAggAAAAgZ1RSQwAAAggAAAAgYlRSQwAAAggAAAAgY2hybQAAAigAAAAkbWx1YwAAAAAAAAABAAAADGVuVVMAAAAaAAAAHABzAFIARwBCACAAYgB1AGkAbAB0AC0AaQBuAABtbHVjAAAAAAAAAAEAAAAMZW5VUwAAADAAAAAcAE4AbwAgAGMAbwBwAHkAcgBpAGcAaAB0ACwAIAB1AHMAZQAgAGYAcgBlAGUAbAB5WFlaIAAAAAAAAPbWAAEAAAAA0y1zZjMyAAAAAAABDEIAAAXe///zJQAAB5MAAP2Q///7of///aIAAAPcAADAblhZWiAAAAAAAABvoAAAOPUAAAOQWFlaIAAAAAAAACSfAAAPhAAAtsNYWVogAAAAAAAAYpcAALeHAAAY2XBhcmEAAAAAAAMAAAACZmYAAPKnAAANWQAAE9AAAApbY2hybQAAAAAAAwAAAACj1wAAVHsAAEzNAACZmgAAJmYAAA9c' | base64 -d > srgb.icc
cp tagged.jpg icc.jpg
exiftool -overwrite_original '-ICC_Profile<=srgb.icc' icc.jpg
exiftool -b -ICC_Profile icc.jpg > check.icc
cmp srgb.icc check.icc
# Restore an explicit comment to exercise the conservative metadata gate.
cp tagged.jpg comment.jpg
exiftool -overwrite_original '-Comment=Unreviewed JPEG comment' comment.jpg
sha256sum ./*.jpg > sources.sha256
keys() {
  # Only synthetic fixtures; log tag names, not values or raw EXIF.
  exiftool -j -G1 -n -u -s -EXIF:all -XMP:all -IPTC:all -Photoshop:all \
    -MPF:all -ICC_Profile:all -ICC_Profile -Trailer:all -Comment -Warning -Error "$1" |
    jq -ce '.[0] | keys'
}
failed=0
positive=0
fallback=0
for name in tagged portrait; do
  printf 'Q80_FIXTURE_KEYS %s ' "$name"
  keys "$name.jpg"
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl" > "$name.log" 2>&1 && [ -s "$name.jxl" ]; then
    positive=$((positive+1))
    echo "Q80_POSITIVE_PASS $name"
  else
    failed=$((failed+1))
    echo "Q80_POSITIVE_FAIL $name"
  fi
  cat "$name.log"
done
for name in small rotated panorama unknown icc comment; do
  printf 'Q80_FIXTURE_KEYS %s ' "$name"
  keys "$name.jpg"
  reason=unsupported_metadata
  [ "$name" != small ] || reason=below_cap
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl" > "$name.log" 2>&1; then
    failed=$((failed+1))
    echo "Q80_FALLBACK_FAIL $name unexpected_conversion"
  elif [ -e "$name.jxl" ] || ! grep -Fx "Q80_RESIZE_KEEP: $reason" "$name.log" >/dev/null; then
    failed=$((failed+1))
    echo "Q80_FALLBACK_FAIL $name unexpected_reason_or_output"
  else
    fallback=$((fallback+1))
    echo "Q80_FALLBACK_PASS $name reason=$reason"
  fi
  cat "$name.log"
done
sha256sum -c sources.sha256
echo "Q80_RESIZE_PILOT_SUMMARY positive=$positive fallback=$fallback failed=$failed"
[ "$failed" -eq 0 ] && [ "$positive" -eq 2 ] && [ "$fallback" -eq 6 ]
