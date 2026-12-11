#!/usr/bin/env bash
# Isolated synthetic SDR photo pilot; not a production conversion task.
set -euo pipefail
export LC_ALL=C
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$work"
cjxl --version
djxl --version
ffmpeg -version | sed -n '1p'
dims() {
  ffprobe -v error -select_streams v:0 -show_entries stream=width,height -of csv=p=0:s=x "$1"
}
bytes() { stat -c %s "$1"; }
decision() {
  local src="$1" out="$2" label="$3" a b result
  a="$(bytes "$src")"; b="$(bytes "$out")"
  result=keep_original
  if (( b < a )); then result=smaller_candidate; fi
  printf 'B1_SIZE fixture=%s source_bytes=%s candidate_bytes=%s decision=%s\n' "$label" "$a" "$b" "$result"
}
metrics() {
  local src="$1" decoded="$2" w="$3" h="$4" label="$5"
  printf 'B1_METRIC fixture=%s canvas=%sx%s (digital resampling only)\n' "$label" "$w" "$h"
  ffmpeg -hide_banner -nostdin -loglevel info -filter_complex_threads 2 \
    -i "$src" -i "$decoded" \
    -filter_complex "[0:v]scale=$w:$h:flags=lanczos,format=yuv444p,setsar=1,split=2[a][b];[1:v]scale=$w:$h:flags=lanczos,format=yuv444p,setsar=1,split=2[c][d];[a][c]psnr[p];[b][d]ssim[s]" \
    -map '[p]' -map '[s]' -f null - 2>&1 | grep -E 'PSNR|SSIM'
}
fixture() {
  local name="$1" sw="$2" sh="$3" tw="$4" th="$5" graph="$6" q="$7"
  local src="$name.jpg" hash input
  ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -f lavfi -i "$graph" \
    -frames:v 1 -c:v mjpeg -q:v "$q" -pix_fmt yuvj444p -threads 1 "$src"
  [[ "$(dims "$src")" == "${sw}x${sh}" ]]
  hash="$(sha256sum "$src")"
  printf 'B1_SOURCE fixture=%s dimensions=%s bytes=%s\n' "$name" "$(dims "$src")" "$(bytes "$src")"
  # Lossless JPEG recompression: exact JPEG round trip, no resize.
  cjxl "$src" "$name-lossless.jxl" --lossless_jpeg=1 -d 0 -e 5 --num_threads=4
  djxl "$name-lossless.jxl" "$name-roundtrip.jpg" --num_threads=4
  cmp "$src" "$name-roundtrip.jpg"
  printf 'B1_LOSSLESS fixture=%s jpeg_byte_identity=PASS\n' "$name"
  decision "$src" "$name-lossless.jxl" "$name-lossless"
  # Fixed fixture dimensions are deliberate; not a generic resize algorithm.
  # Preserve the exact 3:2 aspect ratio and never upscale.
  (( tw <= sw && th <= sh && tw * th <= 16000000 && tw * sh == th * sw ))
  input="$src"
  if (( tw != sw || th != sh )); then
    input="$name-resized.png"
    ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -i "$src" \
      -vf "scale=$tw:$th:flags=lanczos,format=rgb24" -frames:v 1 -threads 1 "$input"
    cjxl "$input" "$name-q80.jxl" -q 80 -e 5 --num_threads=4
  else
    cjxl "$input" "$name-q80.jxl" --lossless_jpeg=0 -q 80 -e 5 --num_threads=4
  fi
  djxl "$name-q80.jxl" "$name-q80.png" --num_threads=4
  [[ "$(dims "$name-q80.png")" == "${tw}x${th}" ]]
  printf 'B1_DIMENSIONS fixture=%s output=%s no_upscale=PASS\n' "$name" "$(dims "$name-q80.png")"
  decision "$src" "$name-q80.jxl" "$name-q80"
  metrics "$src" "$name-q80.png" "$sw" "$sh" "$name-native"
  # 20x30 and 40x60 cm at approx. 300 ppi, not physical print tests.
  metrics "$src" "$name-q80.png" 3543 2362 "$name-print-20x30"
  metrics "$src" "$name-q80.png" 7086 4724 "$name-print-40x60"
  printf '%s\n' "$hash" | sha256sum -c -
  sha256sum "$name-lossless.jxl" "$name-q80.jxl"
}
fixture large-grid 6000 4000 4896 3264 'testsrc2=size=6000x4000:rate=1,drawgrid=w=16:h=16:t=1:c=white@0.18' 3
fixture small-compact 3000 2000 3000 2000 'testsrc=size=3000x2000:rate=1' 12
echo 'B1_PILOT_COMPLETE: synthetic SDR, CPU only, size decisions are candidate decisions; not an optimizer/Immich integration test'
