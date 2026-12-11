#!/usr/bin/env bash
# Real-media encoder comparison only; never use as a production task.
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
probe() {
  ffprobe -v error -select_streams v:0 -show_entries stream=width,height,sample_aspect_ratio,pix_fmt,color_transfer,color_primaries,color_space,avg_frame_rate,r_frame_rate,nb_frames:stream_side_data=rotation:format=duration -of json "$1"
}
decision() {
  local src="$1" out="$2" label="$3" a b result
  a="$(bytes "$src")"; b="$(bytes "$out")"
  result=keep_original
  if (( b < a )); then result=smaller_candidate; fi
  printf 'REAL_SIZE fixture=%s source_bytes=%s candidate_bytes=%s decision=%s\n' "$label" "$a" "$b" "$result"
}
photo_metrics() {
  local src="$1" decoded="$2" w="$3" h="$4" label="$5"
  printf 'REAL_PHOTO_METRIC fixture=%s canvas=%sx%s\n' "$label" "$w" "$h"
  ffmpeg -hide_banner -nostdin -loglevel info -filter_complex_threads 2 \
    -i "$src" -i "$decoded" \
    -filter_complex "[0:v]scale=$w:$h:flags=lanczos,format=yuv444p,setsar=1,split=2[a][b];[1:v]scale=$w:$h:flags=lanczos,format=yuv444p,setsar=1,split=2[c][d];[a][c]psnr[p];[b][d]ssim[s]" \
    -map '[p]' -map '[s]' -f null - 2>&1 | grep -E 'PSNR|SSIM'
}
photo() {
  local name="$1" src="/fixtures/$1.jpg" sw sh tw th hash input orient
  IFS=x read -r sw sh < <(dims "$src")
  orient="$(exiftool -n -s3 -Orientation "$src")"
  if [[ -n "$orient" && "$orient" != 1 ]]; then
    echo "REAL_PHOTO_SKIP fixture=$name reason=orientation_requires_separate_check"; return
  fi
  hash="$(sha256sum "$src")"
  echo "REAL_PHOTO fixture=$name dimensions=$sw x $sh bytes=$(bytes "$src") hash=$hash"
  cjxl "$src" "$name-lossless.jxl" --lossless_jpeg=1 -d 0 -e 5 --num_threads=4
  djxl "$name-lossless.jxl" "$name-roundtrip.jpg" --num_threads=4
  cmp "$src" "$name-roundtrip.jpg"
  echo "REAL_LOSSLESS fixture=$name byte_identity=PASS"
  decision "$src" "$name-lossless.jxl" "$name-lossless"
  tw="$sw"; th="$sh"
  input="$src"
  if (( sw * sh > 16000000 )); then
    # Fit the 24 MP landscape fixture exactly, with no aspect change.
    [[ "$sw" == 6000 && "$sh" == 4000 ]]
    tw=4896; th=3264
    input="$name-resized.png"
    ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -i "$src" \
      -vf "scale=$tw:$th:flags=lanczos,format=rgb24" -frames:v 1 -threads 1 "$input"
    cjxl "$input" "$name-q80.jxl" -q 80 -e 5 --num_threads=4
  else
    cjxl "$input" "$name-q80.jxl" --lossless_jpeg=0 -q 80 -e 5 --num_threads=4
  fi
  djxl "$name-q80.jxl" "$name-q80.png" --num_threads=4
  [[ "$(dims "$name-q80.png")" == "$tw"x"$th" ]]
  (( tw <= sw && th <= sh && tw * th <= 16000000 && tw * sh == th * sw ))
  decision "$src" "$name-q80.jxl" "$name-q80"
  photo_metrics "$src" "$name-q80.png" "$sw" "$sh" "$name-native"
  # Preserve aspect ratio when estimating digital 300 ppi print canvases.
  local long width height
  for long in 3543 7086; do
    if (( sw >= sh )); then width="$long"; height=$((long * sh / sw))
    else height="$long"; width=$((long * sw / sh)); fi
    photo_metrics "$src" "$name-q80.png" "$width" "$height" "$name-print-$long"
  done
  # Matched view and central detail for later human inspection, not a visual PASS.
  for variant in original q80; do
    local image="$src"
    if [[ "$variant" == q80 ]]; then image="$name-q80.png"; fi
    ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -i "$image" \
      -vf "scale='min(iw,1600)':-1:flags=lanczos" -frames:v 1 -threads 1 "/results/$name-$variant-view.png"
    ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -i "$image" \
      -vf "scale=$sw:$sh:flags=lanczos,crop='min(iw,768)':'min(ih,768)'" -frames:v 1 -threads 1 "/results/$name-$variant-crop.png"
  done
  printf '%s\n' "$hash" | sha256sum -c -
  sha256sum "$name-lossless.jxl" "$name-q80.jxl"
}
video() {
  local name="$1" src="/fixtures/$2" info sw sh sar pix transfer rotation hash n a b ratio
  info="$(probe "$src")"
  printf 'REAL_VIDEO_SOURCE fixture=%s %s\n' "$name" "$(jq -c . <<< "$info")"
  sw="$(jq -r '.streams[0].width' <<< "$info")"
  sh="$(jq -r '.streams[0].height' <<< "$info")"
  sar="$(jq -r '.streams[0].sample_aspect_ratio // "N/A"' <<< "$info")"
  pix="$(jq -r '.streams[0].pix_fmt' <<< "$info")"
  transfer="$(jq -r '.streams[0].color_transfer // "unknown"' <<< "$info")"
  rotation="$(jq -r '.streams[0].side_data_list[0].rotation // 0' <<< "$info")"
  if [[ "$pix" != yuv420p && "$pix" != yuvj420p ]] || [[ "$transfer" == smpte2084 || "$transfer" == arib-std-b67 ]]; then
    echo "REAL_VIDEO_SKIP fixture=$name reason=non_SDR_8bit_requires_own_test"; return
  fi
  if [[ "$sar" != 1:1 && "$sar" != N/A && "$sar" != 0:1 ]]; then
    echo "REAL_VIDEO_SKIP fixture=$name reason=non_square_pixels"; return
  fi
  if (( rotation % 180 != 0 )); then a="$sw"; sw="$sh"; sh="$a"; fi
  hash="$(sha256sum "$src")"
  # Compare original presentation timestamps, not only average frame rate.
  ffprobe -v error -select_streams v:0 -show_frames -show_entries frame=best_effort_timestamp_time -of csv=p=0 "$src" | cut -d, -f1 | grep -E '^-?[0-9]+([.][0-9]+)?$' > "$name-source.pts"
  n="$(wc -l < "$name-source.pts")"
  (( n > 0 ))
  for bound in 1080 1440; do
    local long out w h outinfo duration oldduration
    long=$((bound * 16 / 9)); long=$((long / 2 * 2))
    if (( sw >= sh )); then w=$((sw < long ? sw : long)); h=$((sh < bound ? sh : bound))
    else w=$((sw < bound ? sw : bound)); h=$((sh < long ? sh : long)); fi
    out="$name-$bound.mp4"
    ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -i "$src" \
      -map 0:v:0 -map '0:a?' -vf "scale=$w:$h:force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos,setsar=1" \
      -c:v libx265 -preset fast -crf 23 -x265-params pools=2:frame-threads=2:log-level=error \
      -pix_fmt yuv420p -fps_mode passthrough -enc_time_base demux -c:a aac -b:a 128k -movflags +faststart "$out"
    outinfo="$(probe "$out")"
    printf 'REAL_VIDEO_OUTPUT fixture=%s bound=%s %s\n' "$name" "$bound" "$(jq -c . <<< "$outinfo")"
    IFS=x read -r a b < <(dims "$out")
    (( a <= sw && b <= sh && a <= w && b <= h ))
    awk -v a="$a" -v b="$b" -v sw="$sw" -v sh="$sh" 'BEGIN{r=(a/b)/(sw/sh)-1;if(r<0)r=-r;exit(r>0.005)}'
    ffprobe -v error -select_streams v:0 -show_frames -show_entries frame=best_effort_timestamp_time -of csv=p=0 "$out" | cut -d, -f1 | grep -E '^-?[0-9]+([.][0-9]+)?$' > "$out.pts"
    [[ "$(wc -l < "$out.pts")" == "$n" ]]
    duration="$(jq -r '.format.duration' <<< "$outinfo")"
    oldduration="$(jq -r '.format.duration' <<< "$info")"
    awk -v a="$duration" -v b="$oldduration" 'BEGIN{d=a-b;if(d<0)d=-d;exit(d>0.15)}'
    decision "$src" "$out" "$name-$bound"
    awk -v s="$(bytes "$out")" -v t="$duration" 'BEGIN{printf "REAL_VIDEO_GBH=%.8f\n",s/1e9*3600/t}'
    # If timestamps drift, do not report misleading full-frame objective metrics.
    if paste "$name-source.pts" "$out.pts" | awk 'NR==1{x=$1;y=$2}{d=($1-x)-($2-y);if(d<0)d=-d;if(d>0.005)bad=1} END{exit bad}'; then
      ffmpeg -hide_banner -nostdin -loglevel info -filter_complex_threads 2 \
        -i "$out" -i "$src" \
        -filter_complex "[0:v]scale=$sw:$sh:flags=lanczos,setsar=1,settb=AVTB,setpts=PTS-STARTPTS,split=2[a][b];[1:v]setsar=1,settb=AVTB,setpts=PTS-STARTPTS,split=2[c][d];[a][c]psnr=stats_file=psnr.log:shortest=1[p];[b][d]ssim=stats_file=ssim.log:shortest=1[s]" \
        -map '[p]' -map '[s]' -an -f null - 2>&1 | grep -E 'PSNR|SSIM'
      if [[ "$(wc -l < psnr.log)" == "$n" && "$(wc -l < ssim.log)" == "$n" ]]; then
        echo "REAL_VIDEO_METRIC fixture=$name bound=$bound frames=$n comparable=PASS"
      else
        echo "REAL_VIDEO_METRIC fixture=$name bound=$bound comparable=FAIL frame_count_mismatch"
      fi
    else
      echo "REAL_VIDEO_METRIC fixture=$name bound=$bound comparable=SKIP timestamp_drift"
    fi
    ffmpeg -hide_banner -nostdin -v error -xerror -threads 2 -i "$out" -map 0:v:0 -map '0:a?' -f null -
    printf '%s\n' "$hash" | sha256sum -c -
    sha256sum "$out"
  done
}
if [[ -f /fixtures/rainy-landscape.jpg ]]; then
  photo rainy-landscape
else
  echo 'REAL_PHOTO_SKIP fixture=rainy-landscape reason=verified_reference_unavailable'
fi
photo rocks
photo book
video train train.mov
video waterfall waterfall.mp4
echo 'REAL_MEDIA_PILOT_COMPLETE (candidate measurement only; inspect individual SKIPs and metric flags)'
