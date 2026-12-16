#!/usr/bin/env bash
# Real, previously verified public-domain JPEGs. Research only.
# Keep actual original eligibility separate from a deliberately normalized
# photographic test derivative. Never rewrite a source or production media.
set -euo pipefail
export LC_ALL=C
here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
printf '%s' 'AAACTGxjbXMEQAAAbW50clJHQiBYWVogB+oADAANAA4ANAAVYWNzcEFQUEwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAPbWAAEAAAAA0y1sY21zAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAALZGVzYwAAAQgAAAA2Y3BydAAAAUAAAABMd3RwdAAAAYwAAAAUY2hhZAAAAaAAAAAsclhZWgAAAcwAAAAUYlhZWgAAAeAAAAAUZ1hZWgAAAfQAAAAUclRSQwAAAggAAAAgZ1RSQwAAAggAAAAgYlRSQwAAAggAAAAgY2hybQAAAigAAAAkbWx1YwAAAAAAAAABAAAADGVuVVMAAAAaAAAAHABzAFIARwBCACAAYgB1AGkAbAB0AC0AaQBuAABtbHVjAAAAAAAAAAEAAAAMZW5VUwAAADAAAAAcAE4AbwAgAGMAbwBwAHkAcgBpAGcAaAB0ACwAIAB1AHMAZQAgAGYAcgBlAGUAbAB5WFlaIAAAAAAAAPbWAAEAAAAA0y1zZjMyAAAAAAABDEIAAAXe///zJQAAB5MAAP2Q///7of///aIAAAPcAADAblhZWiAAAAAAAABvoAAAOPUAAAOQWFlaIAAAAAAAACSfAAAPhAAAtsNYWVogAAAAAAAAYpcAALeHAAAY2XBhcmEAAAAAAAMAAAACZmYAAPKnAAANWQAAE9AAAApbY2hybQAAAAAAAwAAAACj1wAAVHsAAEzNAACZmgAAJmYAAA9c' | base64 -d > "$work/srgb.icc"
dims() { ffprobe -v error -select_streams v:0 -show_entries stream=width,height -of csv=p=0:s=x "$1"; }
size() { stat -c %s "$1"; }
original_pass=0
original_keep=0
derived_pass=0
derived_keep=0
missing=0
# Compare color-managed, orientation-normalized pixels, not EXIF geometry.
render() {
  magick "$1" -auto-orient -profile "$work/srgb.icc" -strip -define png:color-type=2 -depth 8 "$2"
}
metrics() {
  local reference="$1" decoded="$2" w="$3" h="$4" label="$5"
  printf 'REAL_Q80_METRIC case=%s canvas=%sx%s\n' "$label" "$w" "$h"
  ffmpeg -hide_banner -nostdin -loglevel info -filter_complex_threads 2 \
    -i "$reference" -i "$decoded" \
    -filter_complex "[0:v]scale=$w:$h:flags=lanczos,format=yuv444p,setsar=1,split=2[a][b];[1:v]scale=$w:$h:flags=lanczos,format=yuv444p,setsar=1,split=2[c][d];[a][c]psnr[p];[b][d]ssim[s]" \
    -map '[p]' -map '[s]' -f null - 2>&1 | grep -E 'PSNR|SSIM'
}
trial() {
  local src="$1" name="$2" kind="$3" before out log reason sw sh tw th long w h
  before=$(sha256sum "$src")
  out="$work/$name.jxl"
  log="$work/$name.log"
  echo "REAL_Q80_INPUT case=$name kind=$kind geometry=$(dims "$src") bytes=$(size "$src")"
  # These are public test fixtures only; log tag names, never values.
  exiftool -j -G1 -n -u -s -EXIF:all -XMP:all -IPTC:all -Photoshop:all -MPF:all -ICC_Profile:all -ICC_Profile -Trailer:all -Comment -Warning -Error "$src" |
    jq -ce '.[0] | keys' | sed "s/^/REAL_Q80_KEYS case=$name /"
  if sh "$here/profile-q80-resize.sh" "$src" "$out" > "$log" 2>&1; then
    cat "$log"
    [[ -s "$out" && "$(size "$out")" -lt "$(size "$src")" ]]
    djxl "$out" "$work/$name-decoded.png" --num_threads=4
    render "$src" "$work/$name-reference.png"
    render "$work/$name-decoded.png" "$work/$name-managed.png"
    IFS=x read -r sw sh < <(dims "$work/$name-reference.png")
    IFS=x read -r tw th < <(dims "$work/$name-managed.png")
    (( tw <= sw && th <= sh && tw * th <= 16000000 ))
    # The validated geometry helper defines the expected physical dimensions.
    [[ "$tw"x"$th" == "$(sh "$here/profile-photo-16mp-geometry.sh" "$sw" "$sh")" || "$(sh "$here/profile-photo-16mp-geometry.sh" "$sh" "$sw")" == "$th"x"$tw" ]]
    echo "REAL_Q80_ACCEPT case=$name kind=$kind bytes=$(size "$src")->$(size "$out") geometry=$tw"x"$th"
    metrics "$work/$name-reference.png" "$work/$name-managed.png" "$sw" "$sh" "$name-native"
    for long in 3543 7086; do
      if (( sw >= sh )); then w=$long; h=$((long * sh / sw)); else h=$long; w=$((long * sw / sh)); fi
      metrics "$work/$name-reference.png" "$work/$name-managed.png" "$w" "$h" "$name-print-$long"
    done
    for variant in reference managed; do
      magick "$work/$name-$variant.png" -resize '1600x1600>' "/results/$name-$variant-view.png"
      magick "$work/$name-$variant.png" -resize "$sw"x"$sh"'!' -gravity center -crop "$((sw<768?sw:768))"x"$((sh<768?sh:768))"+0+0 +repage "/results/$name-$variant-crop.png"
    done
    if [[ "$kind" == original ]]; then original_pass=$((original_pass+1)); else derived_pass=$((derived_pass+1)); fi
  else
    cat "$log"
    [[ ! -e "$out" ]]
    reason=$(sed -n 's/^Q80_RESIZE_KEEP: //p' "$log" | tail -n 1)
    # A recognized explicit guard is a keep outcome, not a quality PASS.
    case "$reason" in
      unsupported_metadata|unsupported_icc|unsupported_pixel_format|non_rgb_jpeg|asymmetric_resolution|no_gain|icc_mismatch|metadata_mismatch) ;;
      *) echo "REAL_Q80_UNEXPECTED_FAILURE case=$name reason=$reason"; exit 1 ;;
    esac
    echo "REAL_Q80_KEEP case=$name kind=$kind reason=$reason"
    if [[ "$kind" == original ]]; then original_keep=$((original_keep+1)); else derived_keep=$((derived_keep+1)); fi
  fi
  printf '%s\n' "$before" | sha256sum -c -
}
# Bounded supplemental camera-photo check: source bytes stay untouched.
# Camera EXIF is an indicator, not proof of an untouched camera original.
# Never use normalized derivatives to count an original as eligible.
if [[ "${1:-}" == --camera-only ]]; then
  shift
  [[ "$#" -eq 3 ]]
  screened=0
  not_camera=0
  for name in "$@"; do
    [[ "$name" =~ ^[a-z0-9-]+$ ]]
    src="/fixtures/$name.jpg"
    [[ -f "$src" ]]
    before=$(sha256sum "$src")
    geometry=$(dims "$src")
    IFS=x read -r sw sh <<< "$geometry"
    [[ "$sw" =~ ^[0-9]+$ && "$sh" =~ ^[0-9]+$ ]]
    # Require explicit capture metadata and at least 6 MP for the normal
    # camera cohort. No assumption that the public files are unedited.
    meta=$(exiftool -j -G1 -s -Make -Model -DateTimeOriginal -Software -FileType "$src")
    if (( sw * sh >= 6000000 )) && printf '%s' "$meta" | jq -e '.[0] | .["File:FileType"]=="JPEG" and ([.["IFD0:Make"],.["IFD0:Model"],.["ExifIFD:DateTimeOriginal"]] | all(type=="string" and length>0))' >/dev/null; then
      screened=$((screened+1))
      echo "CAMERA_SCREEN case=$name geometry=$geometry capture_tags=present status=eligible_for_trial"
      trial "$src" "$name-original" original
    else
      not_camera=$((not_camera+1))
      echo "CAMERA_SCREEN case=$name geometry=$geometry status=insufficient_camera_evidence_or_resolution"
    fi
    printf '%s\n' "$before" | sha256sum -c -
  done
  (( screened + not_camera == 3 && original_pass + original_keep == screened ))
  echo "CAMERA_Q80_SUMMARY screened=$screened excluded=$not_camera original_candidate=$original_pass original_keep=$original_keep derivatives=0"
  if (( original_pass == 0 )); then echo 'CAMERA_Q80_QUALITY_OPEN no_original_candidate'; fi
  exit 0
fi
[[ "$#" -eq 0 ]]
for name in rocks book rainy-landscape; do
  src="/fixtures/$name.jpg"
  if [[ ! -f "$src" ]]; then
    [[ "$name" == rainy-landscape ]]
    echo "REAL_Q80_SKIP case=$name reason=verified_reference_unavailable"
    missing=$((missing+1))
    continue
  fi
  before=$(sha256sum "$src")
  trial "$src" "$name-original" original
  # The earlier F077 photo-quality pilot measured these public SDR motifs.
  # If an actual original is protected, use a separate normalized sRGB
  # JPEG derivative of book/landscape for texture/quality comparison only.
  # This is NOT a successful conversion of its original file.
  if [[ "$name" != rocks && ! -s "$work/$name-original.jxl" ]]; then
    magick "$src" -auto-orient -profile "$work/srgb.icc" -strip -sampling-factor 4:4:4 -quality 95 "$work/$name-derivative.jpg"
    trial "$work/$name-derivative.jpg" "$name-derivative" derivative
  fi
  printf '%s\n' "$before" | sha256sum -c -
done
echo "REAL_Q80_SUMMARY original_candidate=$original_pass original_keep=$original_keep derivative_candidate=$derived_pass derivative_keep=$derived_keep missing=$missing"
(( original_pass + original_keep + missing == 3 ))
# A zero-positive outcome is explicit incomplete real-photo quality evidence.
if (( original_pass + derived_pass == 0 )); then
  echo 'REAL_Q80_QUALITY_OPEN no_real_photo_candidate'
fi
