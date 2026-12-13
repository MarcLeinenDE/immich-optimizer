#!/bin/sh
# Experimental JPEG task with a 16 MP ceiling. Never deploy this research gate.
# Exit nonzero -> the optimizer must try the explicit untouched JPEG fallback.
set -eu
[ "$#" -eq 2 ] || exit 2
src=$1
dst=$2
[ -f "$src" ] && [ ! -e "$dst" ] || exit 2
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
reject() { echo "Q80_RESIZE_KEEP: $1" >&2; exit 1; }
dims() { ffprobe -v error -select_streams v:0 -show_entries stream=width,height -of csv=p=0:s=x "$1"; }
meta() {
    exiftool -j -G1 -n -u -s -EXIF:all -XMP:all -IPTC:all -Photoshop:all \
      -MPF:all -ICC_Profile:all -ICC_Profile -Trailer:all -Comment -Warning -Error "$1"
}
[ "$(exiftool -s3 -FileType "$src")" = JPEG ] || reject not_jpeg
[ "$(exiftool -s3 -ColorComponents "$src")" = 3 ] || reject non_rgb_jpeg
pix=$(ffprobe -v error -select_streams v:0 -show_entries stream=pix_fmt -of csv=p=0 "$src")
case "$pix" in yuvj420p|yuvj422p|yuvj444p) ;; *) reject unsupported_pixel_format ;; esac
geometry=$(dims "$src")
sw=$(printf '%s' "$geometry" | cut -d x -f1)
sh=$(printf '%s' "$geometry" | cut -d x -f2)
target=$(sh "$here/profile-photo-16mp-geometry.sh" "$sw" "$sh") || reject geometry
w=$(printf '%s' "$target" | cut -d x -f1)
h=$(printf '%s' "$target" | cut -d x -f2)
meta "$src" > "$work/source.json" || reject metadata_read
# Deliberately narrow recognized tag set. No MakerNotes, embedded thumbnails,
# GPano, unknown XMP/EXIF, IPTC, MPF, trailers or metadata warnings.
# ICC is admitted only by the separate, conservative RGB matrix-profile gate.
# This is not a comprehensive JPEG feature detector. Motion/gain-map
# protection in the surrounding optimizer task is independently required.
icc=0
if jq -e '.[0] | keys | any(startswith("ICC"))' "$work/source.json" >/dev/null; then
  exiftool -b -ICC_Profile "$src" > "$work/source.icc" || reject icc_read
  size=$(stat -c %s "$work/source.icc")
  [ "$size" -ge 132 ] && [ "$size" -le 262144 ] || reject unsupported_icc
  header=$(od -An -tx1 -j12 -N12 "$work/source.icc" | tr -d '[:space:]')
  magic=$(od -An -tx1 -j36 -N4 "$work/source.icc" | tr -d '[:space:]')
  [ "$header" = 6d6e74725247422058595a20 ] && [ "$magic" = 61637370 ] || reject unsupported_icc
  # Only display-class RGB/XYZ matrix + TRC profiles, no LUT/device-link paths.
  jq -e '
    .[0] as $a |
    (["RedMatrixColumn","GreenMatrixColumn","BlueMatrixColumn","RedTRC","GreenTRC","BlueTRC","ICC_Profile"] |
      all(. as $k | $a | has("ICC_Profile:"+$k))) and
    ($a | keys | map(select(startswith("ICC_Profile:"))) - [
      "ICC_Profile:ICC_Profile","ICC_Profile:ProfileDescription","ICC_Profile:ProfileCopyright",
      "ICC_Profile:MediaWhitePoint","ICC_Profile:MediaBlackPoint","ICC_Profile:ChromaticAdaptation",
      "ICC_Profile:RedMatrixColumn","ICC_Profile:GreenMatrixColumn","ICC_Profile:BlueMatrixColumn",
      "ICC_Profile:RedTRC","ICC_Profile:GreenTRC","ICC_Profile:BlueTRC",
      "ICC_Profile:DeviceMfgDesc","ICC_Profile:DeviceModelDesc","ICC_Profile:Luminance",
      "ICC_Profile:Technology","ICC_Profile:ViewingCondDesc"
    ] | length == 0) and
    ($a | keys | map(select(startswith("ICC-meas:") or startswith("ICC-view:"))) - [
      "ICC-meas:MeasurementBacking","ICC-meas:MeasurementFlare","ICC-meas:MeasurementGeometry",
      "ICC-meas:MeasurementIlluminant","ICC-meas:MeasurementObserver",
      "ICC-view:ViewingCondIlluminant","ICC-view:ViewingCondIlluminantType","ICC-view:ViewingCondSurround"
    ] | length == 0) and
    ($a | keys | all((startswith("ICC")|not) or startswith("ICC_Profile:") or startswith("ICC-header:") or startswith("ICC-chrm:") or startswith("ICC-meas:") or startswith("ICC-view:")))
  ' "$work/source.json" >/dev/null || reject unsupported_icc
  icc=1
fi
jq -e --argjson icc "$icc" '
  type=="array" and length==1 and
  (.[0] | ((.["IFD0:Orientation"] // 1) as $o | [1,2,3,4,5,6,7,8] | index($o)!=null) and
    (((.["ExifIFD:ColorSpace"] // 1)==1) or ($icc==1 and .["ExifIFD:ColorSpace"]==65535)) and
    ((keys | map(select(($icc==0) or (startswith("ICC")|not))) - [
      "SourceFile", "IFD0:Make", "IFD0:Model", "IFD0:Orientation",
      "IFD0:ImageWidth", "IFD0:ImageHeight", "IFD0:XResolution", "IFD0:YResolution",
      "IFD0:ResolutionUnit", "IFD0:YCbCrPositioning", "IFD0:ExifOffset",
      "IFD0:GPSInfo", "IFD0:ModifyDate",
      "ExifIFD:ExifVersion", "ExifIFD:FlashpixVersion", "ExifIFD:ComponentsConfiguration",
      "ExifIFD:ColorSpace", "ExifIFD:ExifImageWidth", "ExifIFD:ExifImageHeight",
      "ExifIFD:DateTimeOriginal", "ExifIFD:CreateDate", "ExifIFD:OffsetTimeOriginal",
      "ExifIFD:OffsetTime", "ExifIFD:OffsetTimeDigitized",
      "ExifIFD:SubSecTime", "ExifIFD:SubSecTimeOriginal", "ExifIFD:SubSecTimeDigitized",
      "ExifIFD:ExposureTime", "ExifIFD:FNumber", "ExifIFD:ISO", "ExifIFD:ExposureProgram", "ExifIFD:ExposureCompensation",
      "ExifIFD:MeteringMode", "ExifIFD:Flash", "ExifIFD:FocalLength", "ExifIFD:FocalLengthIn35mmFormat", "ExifIFD:ExposureMode",
      "ExifIFD:WhiteBalance", "ExifIFD:SceneCaptureType", "ExifIFD:LensMake", "ExifIFD:LensModel",
      "GPS:GPSVersionID", "GPS:GPSLatitude", "GPS:GPSLatitudeRef",
      "GPS:GPSLongitude", "GPS:GPSLongitudeRef", "GPS:GPSAltitude", "GPS:GPSAltitudeRef",
      "XMP-x:XMPToolkit", "XMP-dc:Description", "XMP-xmp:Rating"
    ])|length)==0)
' "$work/source.json" >/dev/null || reject unsupported_metadata
# Normalize EXIF orientation explicitly after the physical resize. Never
# combine the transforms with decoder autorotation. The geometry/metadata
# checks below use the displayed axes, not the original stored axes.
orientation=$(jq -er '.[0]["IFD0:Orientation"] // 1' "$work/source.json")
if [ "$target" = "$geometry" ]; then
  filter="format=rgb24"
else
  filter="scale=$w:$h:flags=lanczos,format=rgb24"
fi
case "$orientation" in
  1) ;;
  2) filter="$filter,hflip" ;;
  3) filter="$filter,hflip,vflip" ;;
  4) filter="$filter,vflip" ;;
  5) filter="$filter,transpose=clock,hflip" ;;
  6) filter="$filter,transpose=clock" ;;
  7) filter="$filter,transpose=clock,vflip" ;;
  8) filter="$filter,transpose=cclock" ;;
  *) reject unsupported_metadata ;;
esac
case "$orientation" in
  5|6|7|8)
    # Unequal or only one axis resolution needs explicit semantic handling.
    jq -e '.[0] | .["IFD0:XResolution"] == .["IFD0:YResolution"]' "$work/source.json" >/dev/null || reject asymmetric_resolution
    temp=$w; w=$h; h=$temp
    target="$w"x"$h"
    ;;
esac
# Only the ordinary 8-bit JPEG subset is supported here.
ffmpeg -hide_banner -nostdin -v error -xerror -filter_threads 2 -noautorotate \
  -i "$src" -vf "$filter,format=rgb24" -frames:v 1 -threads 1 "$work/resized.png"
[ "$(dims "$work/resized.png")" = "$target" ] || reject png_geometry
# A PNG without metadata otherwise produces a bare JXL codestream. Force
# the box container before writing EXIF/XMP; do not suppress ExifTool errors.
input="$work/resized.png"
if [ "$icc" -eq 1 ]; then
  # The RGB resize must not silently convert to sRGB. Assign the original
  # profile to the resized samples, then verify both bytes and samples.
  magick "$input" +profile '*' -profile "$work/source.icc" -define png:color-type=2 -depth 8 "$work/profiled.png" || reject icc_attach
  exiftool -b -ICC_Profile "$work/profiled.png" > "$work/attached.icc" || reject icc_attach
  cmp "$work/source.icc" "$work/attached.icc" || reject icc_attach
  magick "$input" -depth 8 rgb:"$work/before.rgb" || reject icc_pixels
  magick "$work/profiled.png" -depth 8 rgb:"$work/after.rgb" || reject icc_pixels
  [ "$(stat -c %s "$work/before.rgb")" -eq "$((w*h*3))" ] && cmp "$work/before.rgb" "$work/after.rgb" || reject icc_pixels
  rm "$work/before.rgb" "$work/after.rgb"
  input="$work/profiled.png"
fi
if [ "$icc" -eq 1 ]; then
  # Default XYB can substitute a generated ICC; non-perceptual VarDCT
  # hit an internal assertion on both ICC controls in libjxl 0.11.2.
  # One bounded trial of the separate modular coding path at Q80.
  # No automatic retries or relaxation of the exact-profile/size gates.
  if ! (ulimit -c 0; cjxl "$input" "$work/candidate.jxl" --container=1 -q 80 -e 5 --num_threads=4 --disable_perceptual_optimizations --modular=1); then
    reject icc_encode
  fi
else
  cjxl "$input" "$work/candidate.jxl" --container=1 -q 80 -e 5 --num_threads=4
fi
signature=$(od -An -tx1 -N12 "$work/candidate.jxl" | tr -d '[:space:]')
[ "$signature" = 0000000c4a584c200d0a870a ] || reject jxl_container
# Copy only specifically reviewed semantic fields; do not copy old geometry,
# thumbnails or opaque metadata. Write the new EXIF dimensions explicitly.
# Do not request tag copying when there are no source metadata tags.
# The separate geometry write still runs for a metadata-free source.
if jq -e '.[0] | keys == ["SourceFile"]' "$work/source.json" >/dev/null; then
  exiftool -overwrite_original -Orientation#=1 "-ExifImageWidth=$w" "-ExifImageHeight=$h" "$work/candidate.jxl"
else
  exiftool -overwrite_original -tagsfromfile "$src" \
  -IFD0:Make -IFD0:Model -IFD0:ModifyDate -IFD0:XResolution -IFD0:YResolution -IFD0:ResolutionUnit \
  -ExifIFD:DateTimeOriginal -ExifIFD:CreateDate -ExifIFD:OffsetTimeOriginal -ExifIFD:OffsetTime \
  -ExifIFD:OffsetTimeDigitized -ExifIFD:SubSecTime -ExifIFD:SubSecTimeOriginal \
  -ExifIFD:SubSecTimeDigitized -ExifIFD:ColorSpace -GPS:all \
  -ExifIFD:ExposureTime -ExifIFD:FNumber -ExifIFD:ISO -ExifIFD:ExposureProgram -ExifIFD:ExposureCompensation \
  -ExifIFD:MeteringMode -ExifIFD:Flash -ExifIFD:FocalLength -ExifIFD:FocalLengthIn35mmFormat -ExifIFD:ExposureMode \
  -ExifIFD:WhiteBalance -ExifIFD:SceneCaptureType -ExifIFD:LensMake -ExifIFD:LensModel \
  -XMP-dc:Description -XMP-xmp:Rating \
  -Orientation#=1 "-ExifImageWidth=$w" "-ExifImageHeight=$h" "$work/candidate.jxl"
fi
meta "$work/candidate.jxl" > "$work/output.json" || reject output_metadata_read
jq -e -s --argjson w "$w" --argjson h "$h" '
  .[0][0] as $a | .[1][0] as $b |
  ($b|type)=="object" and
  ($b["IFD0:Orientation"]==1) and
  ($b["ExifIFD:ExifImageWidth"]==$w) and ($b["ExifIFD:ExifImageHeight"]==$h) and
  ($b|keys|all(test(":(Warning|Error)$")|not)) and
  ([
    "IFD0:Make", "IFD0:Model", "IFD0:ModifyDate", "IFD0:XResolution", "IFD0:YResolution",
    "IFD0:ResolutionUnit", "ExifIFD:DateTimeOriginal", "ExifIFD:CreateDate",
    "ExifIFD:OffsetTimeOriginal", "ExifIFD:OffsetTime", "ExifIFD:OffsetTimeDigitized",
    "ExifIFD:SubSecTime", "ExifIFD:SubSecTimeOriginal", "ExifIFD:SubSecTimeDigitized",
    "ExifIFD:ExposureTime", "ExifIFD:FNumber", "ExifIFD:ISO", "ExifIFD:ExposureProgram", "ExifIFD:ExposureCompensation",
    "ExifIFD:MeteringMode", "ExifIFD:Flash", "ExifIFD:FocalLength", "ExifIFD:FocalLengthIn35mmFormat", "ExifIFD:ExposureMode",
    "ExifIFD:WhiteBalance", "ExifIFD:SceneCaptureType", "ExifIFD:LensMake", "ExifIFD:LensModel",
    "ExifIFD:ColorSpace", "GPS:GPSVersionID", "GPS:GPSLatitude", "GPS:GPSLatitudeRef",
    "GPS:GPSLongitude", "GPS:GPSLongitudeRef", "GPS:GPSAltitude", "GPS:GPSAltitudeRef",
    "XMP-dc:Description", "XMP-xmp:Rating"
  ] | all(. as $k | ($a|has($k)|not) or ($a[$k]==$b[$k])))
' "$work/source.json" "$work/output.json" >/dev/null || reject metadata_mismatch
if [ "$icc" -eq 1 ]; then
  djxl "$work/candidate.jxl" "$work/decoded.png" --num_threads=4 --orig_icc_out="$work/original.icc" --icc_out="$work/decoded.icc" || reject icc_decode
  exiftool -b -ICC_Profile "$work/decoded.png" > "$work/png.icc" || reject icc_decode
  # Distinguish original-profile substitution from decoder/PNG changes
  # without logging profile contents or fingerprints.
  for kind in original decoded png; do
    if ! cmp -s "$work/source.icc" "$work/$kind.icc"; then
      echo "Q80_ICC_MISMATCH stage=$kind" >&2
      reject icc_mismatch
    fi
  done
  echo "Q80_ICC_PROFILE exact_original_and_decoded=PASS"
else
  djxl "$work/candidate.jxl" "$work/decoded.png" --num_threads=4
fi
[ "$(dims "$work/decoded.png")" = "$target" ] || reject jxl_geometry
ffmpeg -hide_banner -nostdin -v error -xerror -threads 2 -i "$work/decoded.png" -f null -
a=$(stat -c %s "$src")
b=$(stat -c %s "$work/candidate.jxl")
if [ "$b" -le 0 ] || [ "$b" -ge "$a" ]; then
  echo "Q80_SIZE_REJECT input=$a candidate=$b" >&2
  reject no_gain
fi
mv "$work/candidate.jxl" "$dst"
echo "Q80_RESIZE_CANDIDATE $geometry->$target bytes=$a->$b metadata=checked"
