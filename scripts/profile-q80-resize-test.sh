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
fixture 4000x4000 exact-cap.jpg
# Synthetic smartphone-style exposure and lens metadata (not a real handset).
cp tagged.jpg phone.jpg
exiftool -overwrite_original '-ExifIFD:ExposureTime=1/125' '-ExifIFD:FNumber=1.8' '-ExifIFD:ISO=125' '-ExifIFD:ExposureProgram#=2' '-ExifIFD:ExposureCompensation=-0.3' '-ExifIFD:MeteringMode#=5' '-ExifIFD:Flash#=16' '-ExifIFD:FocalLength=5.4' '-ExifIFD:FocalLengthIn35mmFormat=24' '-ExifIFD:ExposureMode#=0' '-ExifIFD:WhiteBalance#=0' '-ExifIFD:SceneCaptureType#=0' '-ExifIFD:LensMake=PilotLens' '-ExifIFD:LensModel=Pilot 5.4mm f/1.8' phone.jpg
# Aggressively compressed JPEG, intended to exercise the strict size gate.
ffmpeg -hide_banner -nostdin -v error -filter_threads 2 -f lavfi \
  -i 'testsrc2=size=640x480:rate=1,noise=alls=90:allf=u:all_seed=42' \
  -frames:v 1 -c:v mjpeg -q:v 31 -pix_fmt yuvj420p -threads 1 no-gain.jpg
exiftool -overwrite_original -Comment= no-gain.jpg
fixture 1200x800 tiny.jpg
cp small.jpg small-rotated.jpg
exiftool -overwrite_original -Orientation#=6 small-rotated.jpg
cp small.jpg small-protected.jpg
exiftool -overwrite_original "-Comment=Unreviewed small image comment" small-protected.jpg
cp tagged.jpg rotated.jpg
exiftool -overwrite_original -Orientation#=6 "-Comment=Unreviewed rotated image comment" rotated.jpg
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
cp small.jpg small-icc.jpg
exiftool -overwrite_original '-ICC_Profile<=srgb.icc' -ColorSpace#=1 small-icc.jpg
# Restore an explicit comment to exercise the conservative metadata gate.
cp icc.jpg icc-protected.jpg
exiftool -overwrite_original "-Comment=Unreviewed ICC comment" icc-protected.jpg
cp tagged.jpg uncalibrated.jpg
exiftool -overwrite_original -ColorSpace#=65535 uncalibrated.jpg
cp tagged.jpg comment.jpg
exiftool -overwrite_original '-Comment=Unreviewed JPEG comment' comment.jpg
# Independent asymmetric color oracle for all eight EXIF orientations.
# Strongly colored quadrants with a fine grid make a size-saving control.
ffmpeg -hide_banner -nostdin -v error -filter_threads 2 -f lavfi \
  -i 'color=c=red:size=6000x4000:rate=1,drawbox=x=3000:y=0:w=3000:h=2000:color=0x00ff00:t=fill,drawbox=x=0:y=2000:w=3000:h=2000:color=blue:t=fill,drawbox=x=3000:y=2000:w=3000:h=2000:color=yellow:t=fill,drawgrid=w=16:h=16:t=1:c=white@0.18' \
  -frames:v 1 -c:v mjpeg -q:v 2 -pix_fmt yuvj444p -threads 1 quadrant.jpg
exiftool -overwrite_original -Comment= quadrant.jpg
for o in 1 2 3 4 5 6 7 8; do
  cp quadrant.jpg "orientation-$o.jpg"
  exiftool -overwrite_original "-Orientation#=$o" -XResolution=72 -YResolution=72 "orientation-$o.jpg"
  [ "$(exiftool -n -s3 -Orientation "orientation-$o.jpg")" = "$o" ]
done
cp orientation-6.jpg asymmetric.jpg
exiftool -overwrite_original -XResolution=72 -YResolution=144 asymmetric.jpg
# Synthetic Display-P3 primaries and sRGB transfer, LittleCMS matrix profile.
printf '%s' 'AAACSGxjbXMEQAAAbW50clJHQiBYWVogB+oADAANABEAMAAlYWNzcEFQUEwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAPbWAAEAAAAA0y1sY21zAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAALZGVzYwAAAQgAAAA0Y3BydAAAATwAAABMd3RwdAAAAYgAAAAUY2hhZAAAAZwAAAAsclhZWgAAAcgAAAAUYlhZWgAAAdwAAAAUZ1hZWgAAAfAAAAAUclRSQwAAAgQAAAAgZ1RSQwAAAgQAAAAgYlRSQwAAAgQAAAAgY2hybQAAAiQAAAAkbWx1YwAAAAAAAAABAAAADGVuVVMAAAAYAAAAHABSAEcAQgAgAGIAdQBpAGwAdAAtAGkAbm1sdWMAAAAAAAAAAQAAAAxlblVTAAAAMAAAABwATgBvACAAYwBvAHAAeQByAGkAZwBoAHQALAAgAHUAcwBlACAAZgByAGUAZQBsAHlYWVogAAAAAAAA9tYAAQAAAADTLXNmMzIAAAAAAAEMQgAABd7///MlAAAHkwAA/ZD///uh///9ogAAA9wAAMBuWFlaIAAAAAAAAIPfAAA9v////7tYWVogAAAAAAAAKDgAABELAADIuVhZWiAAAAAAAABKvwAAsTcAAAq5cGFyYQAAAAAAAwAAAAJmZgAA8qcAAA1ZAAAT0AAACltjaHJtAAAAAAADAAAAAK4UAABR7AAAQ9cAALCkAAAmZgAAD1w=' | base64 -d > p3.icc
# Mid-saturation patches are sensitive to missing/wrong profile assignment.
ffmpeg -hide_banner -nostdin -v error -filter_threads 2 -f lavfi \
  -i 'color=c=0xc05030:size=6000x4000:rate=1,drawbox=x=3000:y=0:w=3000:h=2000:color=0x40b060:t=fill,drawbox=x=0:y=2000:w=3000:h=2000:color=0x5060b0:t=fill,drawbox=x=3000:y=2000:w=3000:h=2000:color=0xd0b050:t=fill,drawgrid=w=16:h=16:t=1:c=white@0.18' \
  -frames:v 1 -c:v mjpeg -q:v 2 -pix_fmt yuvj444p -threads 1 p3.jpg
exiftool -overwrite_original -Comment= '-ICC_Profile<=p3.icc' -ColorSpace#=65535 p3.jpg
exiftool -b -ICC_Profile p3.jpg > check-p3.icc
cmp p3.icc check-p3.icc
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
for name in small-protected rotated panorama unknown icc-protected uncalibrated comment asymmetric no-gain; do
  printf 'Q80_FIXTURE_KEYS %s ' "$name"
  keys "$name.jpg"
  reason=unsupported_metadata
  [ "$name" != asymmetric ] || reason=asymmetric_resolution
  [ "$name" != no-gain ] || reason=no_gain
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl" > "$name.log" 2>&1; then
    failed=$((failed+1))
    echo "Q80_FALLBACK_FAIL $name unexpected_conversion"
  elif [ -e "$name.jxl" ] || ! grep -Fx "Q80_RESIZE_KEEP: $reason" "$name.log" >/dev/null; then
    failed=$((failed+1))
    echo "Q80_FALLBACK_FAIL $name unexpected_reason_or_output"
  elif [ "$name" = no-gain ] && ! awk '/^Q80_SIZE_REJECT / {split($2,a,"="); split($3,b,"="); if (a[2]+0>0 && b[2]+0>=a[2]+0) ok=1} END {exit !ok}' "$name.log"; then
    failed=$((failed+1))
    echo "Q80_FALLBACK_FAIL no-gain missing_measured_size_rejection"
  else
    fallback=$((fallback+1))
    echo "Q80_FALLBACK_PASS $name reason=$reason"
  fi
  cat "$name.log"
done
# Check actual decoded pixel arrangement, not just EXIF and geometry.
# RGB means over a small patch well inside each quadrant tolerate Q80 loss
# and the grid, but reject incorrect rotation, mirroring or double rotation.
quadrants() {
  w=$2; h=$3
  result=
  for y in "$((h/4))" "$((3*h/4))"; do
    for x in "$((w/4))" "$((3*w/4))"; do
      rgb=$(magick "$1" -crop "64x64+$x+$y" +repage -scale '1x1!' -depth 8 rgb:- | od -An -tu1)
      c=$(printf '%s\n' "$rgb" | awk 'NF==3 {
        r=$1; g=$2; b=$3;
        if(r>170 && g<100 && b<100) print "R";
        else if(g>170 && r<100 && b<100) print "G";
        else if(b>170 && r<100 && g<100) print "B";
        else if(r>170 && g>170 && b<100) print "Y";
        else print "?";
      }')
      result="$result$c"
    done
  done
  printf '%s\n' "$result"
}
oriented=0
for o in 1 2 3 4 5 6 7 8; do
  case "$o" in
    1) expected=RGBY ;; 2) expected=GRYB ;; 3) expected=YBGR ;; 4) expected=BYRG ;;
    5) expected=RBGY ;; 6) expected=BRYG ;; 7) expected=YGBR ;; 8) expected=GYRB ;;
  esac
  case "$o" in 1|2|3|4) w=4898; h=3265 ;; *) w=3265; h=4898 ;; esac
  name="orientation-$o"
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl" > "$name.log" 2>&1 &&
    djxl "$name.jxl" "$name.png" --num_threads=4 &&
    [ "$(ffprobe -v error -select_streams v:0 -show_entries stream=width,height -of csv=p=0:s=x "$name.png")" = "$w"x"$h" ] &&
    [ "$(exiftool -n -s3 -Orientation "$name.jxl")" = 1 ] &&
    [ "$(quadrants "$name.png" "$w" "$h")" = "$expected" ]; then
    oriented=$((oriented+1))
    echo "Q80_ORIENTATION_PASS input=$o output=1 geometry=$w"x"$h pixels=$expected"
  else
    failed=$((failed+1))
    echo "Q80_ORIENTATION_FAIL input=$o expected=$expected"
  fi
  cat "$name.log"
done
# Independent color-managed comparison: average patches in sRGB after
# converting both the input JPEG and decoded PNG through LittleCMS.
patches() {
  w=$2; h=$3
  for y in "$((h/4))" "$((3*h/4))"; do
    for x in "$((w/4))" "$((3*w/4))"; do
      magick "$1" -crop "64x64+$x+$y" +repage -profile srgb.icc -scale '1x1!' -depth 8 rgb:- | od -An -tu1
    done
  done
}
icc_pass=0
for name in icc p3; do
  profile=srgb.icc
  [ "$name" != p3 ] || profile=p3.icc
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl" > "$name.log" 2>&1 &&
    [ -s "$name.jxl" ] &&
    djxl "$name.jxl" "$name.png" --num_threads=4 --orig_icc_out="$name.orig.icc" --icc_out="$name.dec.icc" &&
    cmp "$profile" "$name.orig.icc" && cmp "$profile" "$name.dec.icc" &&
    patches "$name.jpg" 6000 4000 > "$name.src.rgb" &&
    patches "$name.png" 4898 3265 > "$name.out.rgb" &&
    paste "$name.src.rgb" "$name.out.rgb" | awk 'NF!=6 {bad=1} {for(i=1;i<=3;i++){d=$i-$(i+3); if(d<0)d=-d; if(d>25)bad=1; if(d>max)max=d}} END {print "Q80_ICC_PATCH_MAX_DELTA",max+0; exit (NR!=4 || bad)}'; then
    icc_pass=$((icc_pass+1))
    echo "Q80_ICC_PASS $name"
  else
    failed=$((failed+1))
    echo "Q80_ICC_FAIL $name"
  fi
  cat "$name.log"
done
# Ordinary photos at or below 16 MP must retain their pixel dimensions
# (apart from the displayed-axis swap when normalizing EXIF orientation).
native=0
for name in small exact-cap tiny small-rotated small-icc; do
  case "$name" in
    small|small-icc) expected=4032x3024 ;;
    exact-cap) expected=4000x4000 ;;
    tiny) expected=1200x800 ;;
    small-rotated) expected=3024x4032 ;;
  esac
  if sh "$here/profile-q80-resize.sh" "$name.jpg" "$name.jxl" > "$name.log" 2>&1 &&
    [ -s "$name.jxl" ] &&
    djxl "$name.jxl" "$name.png" --num_threads=4 &&
    [ "$(ffprobe -v error -select_streams v:0 -show_entries stream=width,height -of csv=p=0:s=x "$name.png")" = "$expected" ] &&
    [ "$(exiftool -n -s3 -Orientation "$name.jxl")" = 1 ] &&
    [ "$(stat -c %s "$name.jxl")" -lt "$(stat -c %s "$name.jpg")" ]; then
    native=$((native+1))
    echo "Q80_NATIVE_SIZE_PASS case=$name geometry=$expected"
  else
    failed=$((failed+1))
    echo "Q80_NATIVE_SIZE_FAIL case=$name expected=$expected"
  fi
  cat "$name.log"
done
# Non-vacuous independent metadata readback for the synthetic phone tags.
phone_pass=0
printf 'Q80_FIXTURE_KEYS phone '
keys phone.jpg
# Show unexpected newly introduced keys only, never raw metadata values.
# Group-qualified fixture writes avoid ambiguous ExifTool destinations.
jq -nc --argjson before "$(keys tagged.jpg)" --argjson after "$(keys phone.jpg)" \
  --argjson reviewed '["ExifIFD:ExposureTime","ExifIFD:FNumber","ExifIFD:ISO","ExifIFD:ExposureProgram","ExifIFD:ExposureCompensation","ExifIFD:MeteringMode","ExifIFD:Flash","ExifIFD:FocalLength","ExifIFD:FocalLengthIn35mmFormat","ExifIFD:ExposureMode","ExifIFD:WhiteBalance","ExifIFD:SceneCaptureType","ExifIFD:LensMake","ExifIFD:LensModel"]' '$after - $before - $reviewed' | sed 's/^/Q80_PHONE_EXTRA_KEYS /'
phone_tags() {
  exiftool -j -G1 -n -s -ExifIFD:ExposureTime -ExifIFD:FNumber -ExifIFD:ISO -ExifIFD:ExposureProgram -ExifIFD:ExposureCompensation -ExifIFD:MeteringMode -ExifIFD:Flash -ExifIFD:FocalLength -ExifIFD:FocalLengthIn35mmFormat -ExifIFD:ExposureMode -ExifIFD:WhiteBalance -ExifIFD:SceneCaptureType -ExifIFD:LensMake -ExifIFD:LensModel "$1" |
    jq -cSe '.[0] | del(.SourceFile) | select(length == 14)'
}
if phone_tags phone.jpg > phone.src.json &&
  sh "$here/profile-q80-resize.sh" phone.jpg phone.jxl > phone.log 2>&1 &&
  [ -s phone.jxl ] &&
  phone_tags phone.jxl > phone.out.json &&
  cmp phone.src.json phone.out.json; then
  phone_pass=1
  echo "Q80_PHONE_METADATA_PASS fields=14"
else
  failed=$((failed+1))
  echo "Q80_PHONE_METADATA_FAIL"
fi
[ ! -f phone.log ] || cat phone.log
sha256sum -c sources.sha256
echo "Q80_RESIZE_PILOT_SUMMARY positive=$positive fallback=$fallback orientation=$oriented icc=$icc_pass native=$native phone=$phone_pass failed=$failed"
[ "$failed" -eq 0 ] && [ "$positive" -eq 2 ] && [ "$fallback" -eq 9 ] && [ "$oriented" -eq 8 ] && [ "$icc_pass" -eq 2 ] && [ "$native" -eq 5 ] && [ "$phone_pass" -eq 1 ]
