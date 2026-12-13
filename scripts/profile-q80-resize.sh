#!/bin/sh
# Experimental high-resolution JPEG task. Never deploy this research gate.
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
[ "$target" != "$geometry" ] || reject below_cap
w=$(printf '%s' "$target" | cut -d x -f1)
h=$(printf '%s' "$target" | cut -d x -f2)
meta "$src" > "$work/source.json" || reject metadata_read
# Deliberately narrow recognized tag set. No MakerNotes, embedded thumbnails,
# ICC, GPano, unknown XMP/EXIF, IPTC, MPF, trailers or metadata warnings.
# This is not a comprehensive JPEG feature detector. Motion/gain-map
# protection in the surrounding optimizer task is independently required.
jq -e '
  type=="array" and length==1 and
  (.[0] | ((.["IFD0:Orientation"] // 1)==1) and
    ((.["ExifIFD:ColorSpace"] // 1)==1) and
    ((keys - [
      "SourceFile", "IFD0:Make", "IFD0:Model", "IFD0:Orientation",
      "IFD0:ImageWidth", "IFD0:ImageHeight", "IFD0:XResolution", "IFD0:YResolution",
      "IFD0:ResolutionUnit", "IFD0:YCbCrPositioning", "IFD0:ExifOffset",
      "IFD0:GPSInfo", "IFD0:ModifyDate",
      "ExifIFD:ExifVersion", "ExifIFD:FlashpixVersion", "ExifIFD:ComponentsConfiguration",
      "ExifIFD:ColorSpace", "ExifIFD:ExifImageWidth", "ExifIFD:ExifImageHeight",
      "ExifIFD:DateTimeOriginal", "ExifIFD:CreateDate", "ExifIFD:OffsetTimeOriginal",
      "ExifIFD:OffsetTime", "ExifIFD:OffsetTimeDigitized",
      "ExifIFD:SubSecTime", "ExifIFD:SubSecTimeOriginal", "ExifIFD:SubSecTimeDigitized",
      "GPS:GPSVersionID", "GPS:GPSLatitude", "GPS:GPSLatitudeRef",
      "GPS:GPSLongitude", "GPS:GPSLongitudeRef", "GPS:GPSAltitude", "GPS:GPSAltitudeRef",
      "XMP-x:XMPToolkit", "XMP-dc:Description", "XMP-xmp:Rating"
    ])|length)==0)
' "$work/source.json" >/dev/null || reject unsupported_metadata
# Orientation is already 1 (or absent), so no rotation is applied.
# Only the ICC-free, ordinary 8-bit JPEG subset is in this first pilot.
ffmpeg -hide_banner -nostdin -v error -xerror -filter_threads 2 -noautorotate \
  -i "$src" -vf "scale=$w:$h:flags=lanczos,format=rgb24" -frames:v 1 -threads 1 "$work/resized.png"
[ "$(dims "$work/resized.png")" = "$target" ] || reject png_geometry
# A PNG without metadata otherwise produces a bare JXL codestream. Force
# the box container before writing EXIF/XMP; do not suppress ExifTool errors.
cjxl "$work/resized.png" "$work/candidate.jxl" --container=1 -q 80 -e 5 --num_threads=4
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
    "ExifIFD:ColorSpace", "GPS:GPSVersionID", "GPS:GPSLatitude", "GPS:GPSLatitudeRef",
    "GPS:GPSLongitude", "GPS:GPSLongitudeRef", "GPS:GPSAltitude", "GPS:GPSAltitudeRef",
    "XMP-dc:Description", "XMP-xmp:Rating"
  ] | all(. as $k | ($a|has($k)|not) or ($a[$k]==$b[$k])))
' "$work/source.json" "$work/output.json" >/dev/null || reject metadata_mismatch
djxl "$work/candidate.jxl" "$work/decoded.png" --num_threads=4
[ "$(dims "$work/decoded.png")" = "$target" ] || reject jxl_geometry
ffmpeg -hide_banner -nostdin -v error -xerror -threads 2 -i "$work/decoded.png" -f null -
a=$(stat -c %s "$src")
b=$(stat -c %s "$work/candidate.jxl")
[ "$b" -gt 0 ] && [ "$b" -lt "$a" ] || reject no_gain
mv "$work/candidate.jxl" "$dst"
echo "Q80_RESIZE_CANDIDATE $geometry->$target bytes=$a->$b metadata=checked"
