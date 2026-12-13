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
sha256sum ./*.jpg > sources.sha256
for name in tagged portrait; do
  sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl"
  [ -s "$name.jxl" ]
  echo "Q80_POSITIVE_PASS $name"
done
for name in small rotated panorama unknown icc; do
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl"; then
    echo "unexpected conversion: $name" >&2; exit 1
  fi
  [ ! -e "$name.jxl" ]
  echo "Q80_FALLBACK_PASS $name"
done
sha256sum -c sources.sha256
echo 'Q80_RESIZE_PILOT_COMPLETE positive=2 fallback=5'
