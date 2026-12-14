#!/usr/bin/env bash
# Research-only encode probe. Run in the target optimizer container with a
# disposable, read-only SDR reference. No service, upload or original changes.
set -euo pipefail
export LC_ALL=C
if [[ $# != 2 && $# != 3 ]]; then
  echo "Usage: $0 SOURCE.mp4 cpu|qsv|vaapi [Intel render node]" >&2; exit 2
fi
src=$(realpath "$1"); mode=$2; device=${3:-/dev/dri/renderD128}
[[ -f "$src" ]]
case "$mode" in cpu|qsv|vaapi) ;; *) exit 2;; esac
for tool in ffmpeg ffprobe jq timeout sha256sum; do command -v "$tool" >/dev/null; done
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
hash=$(sha256sum "$src")
ffmpeg -version | sed -n '1p'
printf 'B4_MODE=%s\n' "$mode"
if [[ "$mode" != cpu ]]; then
  node=$(basename "$device")
  [[ "$node" =~ ^renderD[0-9]+$ && -c "$device" && -r "$device" && -w "$device" ]] || { echo 'B4_BLOCKED missing/inaccessible render node'; exit 3; }
  sys=/sys/class/drm/$node/device
  [[ $(cat "$sys/vendor") == 0x8086 ]] || { echo 'B4_BLOCKED render node not verified Intel'; exit 3; }
  printf 'B4_DEVICE=%s vendor=%s pci_device=%s driver=%s\n' "$device" "$(cat "$sys/vendor")" "$(cat "$sys/device")" "$(readlink -f "$sys/driver")"
  if command -v vainfo >/dev/null; then vainfo --display drm --device "$device" 2>&1 || echo 'B4_VAINFO unavailable'; fi
fi
# Narrow B4 fixture: one ordinary square-pixel 8-bit BT.709 video stream,
# no audio/data/rotation, explicit limited range. Use the verified B4 fixture.
info=$(ffprobe -v error -show_streams -of json "$src")
jq -e '(.streams|length)==1 and (.streams[0] | .codec_type=="video" and  .pix_fmt=="yuv420p" and .color_range=="tv" and .color_space=="bt709" and .color_transfer=="bt709" and .color_primaries=="bt709" and .sample_aspect_ratio=="1:1" and ((.side_data_list // [])|length)==0)' <<< "$info" >/dev/null || { echo 'B4_BLOCKED fixture outside SDR video-only scope'; exit 3; }
w=$(jq -r '.streams[0].width' <<< "$info"); h=$(jq -r '.streams[0].height' <<< "$info")
# Do not silently drop malformed/missing timestamps or parse side-data dumps.
pts() {
  ffprobe -v error -select_streams v:0 -show_frames \
    -show_entries frame=best_effort_timestamp_time -of json "$1" |
    jq -er '.frames | if length==0 then error("no frames") else
      .[] | .best_effort_timestamp_time |
      if type=="string" and test("^-?[0-9]+([.][0-9]+)?$") then . else error("invalid PTS") end
      end'
}
pts "$src" > "$work/source.pts"
n=$(wc -l < "$work/source.pts"); (( n > 0 ))
for bound in 1080 1440; do
  long=$((bound*16/9/2*2))
  if (( w >= h )); then maxw=$long; maxh=$bound; else maxw=$bound; maxh=$long; fi
  (( maxw <= w )) || maxw=$w; (( maxh <= h )) || maxh=$h
  scale="scale=$maxw:$maxh:force_original_aspect_ratio=decrease:force_divisible_by=2:flags=lanczos,setsar=1"
  init=(); enc=(); filter=$scale
  case "$mode" in
    cpu) enc=(-c:v libx265 -preset fast -crf 23 -x265-params pools=2:frame-threads=2:log-level=error -pix_fmt yuv420p);;
    qsv) init=(-init_hw_device "vaapi=va:$device" -init_hw_device qsv=qs@va -filter_hw_device qs); filter+=',format=nv12,hwupload=extra_hw_frames=64'; enc=(-c:v hevc_qsv -global_quality 23);;
    vaapi) init=(-init_hw_device "vaapi=va:$device" -filter_hw_device va); filter+=',format=nv12,hwupload'; enc=(-c:v hevc_vaapi -qp 23);;
  esac
  out="$work/$mode-$bound.mp4"
  start=$(date +%s%N)
  if ! timeout 600 ffmpeg -hide_banner -nostdin -loglevel verbose -filter_threads 2 "${init[@]}" -i "$src" -map 0:v:0 -an -vf "$filter" "${enc[@]}" -color_range tv -color_primaries bt709 -color_trc bt709 -colorspace bt709 -fps_mode passthrough -enc_time_base demux "$out" > "$work/encode.log" 2>&1; then
    cat "$work/encode.log"; echo "B4_FAIL mode=$mode bound=$bound (no implicit fallback)"; exit 1
  fi
  end=$(date +%s%N); cat "$work/encode.log"
  meta=$(ffprobe -v error -show_streams -show_format -of json "$out")
  jq -e '(.streams|length)==1 and (.streams[0]|.codec_name=="hevc" and  .pix_fmt=="yuv420p" and .color_range=="tv" and .color_space=="bt709" and .color_transfer=="bt709" and .color_primaries=="bt709" and .sample_aspect_ratio=="1:1")' <<< "$meta" >/dev/null
  ow=$(jq -r '.streams[0].width' <<< "$meta"); oh=$(jq -r '.streams[0].height' <<< "$meta")
  (( ow <= w && oh <= h && ow <= maxw && oh <= maxh ))
  # The pinned 4K portrait benchmark must reach the exact target geometry.
  if (( w == 2160 && h == 3840 )); then (( ow == bound && oh == long )); fi
  awk -v a="$ow" -v b="$oh" -v w="$w" -v h="$h" 'BEGIN {d=(a/b)/(w/h)-1;if(d<0)d=-d;exit(d>0.005)}'
  pts "$out" > "$work/out.pts"; [[ $(wc -l < "$work/out.pts") == "$n" ]]
  paste "$work/source.pts" "$work/out.pts" | awk 'NR==1{x=$1;y=$2}{d=($1-x)-($2-y);if(d<0)d=-d;if(d>0.005)bad=1}END{exit bad}'
  ffmpeg -hide_banner -nostdin -v error -xerror -threads 2 -i "$out" -map 0:v:0 -f null -
  printf '%s\n' "$hash" | sha256sum -c -
  a=$(stat -c %s "$src"); b=$(stat -c %s "$out"); decision=keep_original; (( b >= a )) || decision=smaller_candidate
  awk -v mode="$mode" -v bound="$bound" -v n="$n" -v a="$a" -v b="$b" -v dt="$((end-start))" -v w="$ow" -v h="$oh" -v decision="$decision" 'BEGIN{printf "B4_RESULT mode=%s bound=%d dimensions=%dx%d frames=%d seconds=%.3f fps=%.2f source_bytes=%d output_bytes=%d decision=%s decode_pts_color=PASS\n",mode,bound,w,h,n,dt/1e9,n*1e9/dt,a,b,decision}'
done
