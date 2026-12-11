#!/usr/bin/env bash
# Isolated HDR diagnostic, not a production conversion profile.
set -euo pipefail
export LC_ALL=C
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$work"
src=/fixtures/train.mov
out=train-hlg-base.mp4
hash="$(sha256sum "$src")"
ffmpeg -version | sed -n '1p'
inspect() {
  local file="$1" prefix="$2"
  ffprobe -v error -show_streams -show_format -of json "$file" > "$prefix-streams.json"
  ffprobe -v error -select_streams v:0 -show_frames \
    -show_entries frame=best_effort_timestamp_time:frame_side_data=side_data_type \
    -of json "$file" > "$prefix-frames.json"
  jq -r '.frames[].best_effort_timestamp_time' "$prefix-frames.json" > "$prefix.pts"
  printf 'HDR_STREAMS %s ' "$prefix"
  jq -c '{streams:[.streams[]|{codec_type,codec_name,profile,codec_tag_string,width,height,pix_fmt,color_range,color_space,color_transfer,color_primaries,sample_aspect_ratio,avg_frame_rate,nb_frames,side_data_list}],duration:.format.duration}' "$prefix-streams.json"
  printf 'HDR_FRAME_SIDE_DATA %s ' "$prefix"
  jq -c '[.frames[]|.side_data_list[]?|.side_data_type]|group_by(.)|map({type:.[0],count:length})' "$prefix-frames.json"
  printf 'HDR_SIZE %s %s\n' "$prefix" "$(stat -c %s "$file")"
}
inspect "$src" source
jq -e '[.streams[]|select(.codec_type=="video")][0] |
  .width==1920 and .height==1080 and .pix_fmt=="yuv420p10le" and
  .color_transfer=="arib-std-b67" and .color_primaries=="bt2020" and
  .color_space=="bt2020nc" and any(.side_data_list[]?; .rotation==-90)' source-streams.json >/dev/null
# Retain a diagnostic record of Dolby Vision/HDR10+ and other side data.
# Even when x265 preserves basic HLG signaling, do not claim dynamic HDR equivalence.
if jq -e 'any(.streams[]|.side_data_list[]?; ((.side_data_type // "")|test("DOVI|Dolby Vision|HDR10\\+";"i")))' source-streams.json >/dev/null ||
   jq -e 'any(.frames[]|.side_data_list[]?; ((.side_data_type // "")|test("DOVI|Dolby Vision|HDR10\\+";"i")))' source-frames.json >/dev/null; then
  echo 'HDR_DYNAMIC_METADATA source=present; HLG-only encode is diagnostic, not replacement'
else
  echo 'HDR_DYNAMIC_METADATA source=not_detected_by_ffprobe; full preservation still unproven'
fi
# Input is already within both requested resolution caps. Do not upscale or resize.
# FFmpeg autorotates to portrait; preserve timing and audio stream bytes.
ffmpeg -hide_banner -nostdin -loglevel error -filter_threads 2 -i "$src" \
  -map 0:v:0 -map '0:a?' -map_metadata 0 \
  -c:v libx265 -preset fast -crf 23 -x265-params pools=2:frame-threads=2:log-level=error \
  -pix_fmt yuv420p10le -color_primaries bt2020 -colorspace bt2020nc -color_trc arib-std-b67 \
  -fps_mode passthrough -enc_time_base demux -tag:v hvc1 -c:a copy -movflags +faststart "$out"
inspect "$out" candidate
jq -e '[.streams[]|select(.codec_type=="video")][0] |
  .codec_name=="hevc" and .width==1080 and .height==1920 and .pix_fmt=="yuv420p10le" and
  .color_transfer=="arib-std-b67" and .color_primaries=="bt2020" and .color_space=="bt2020nc" and
  all(.side_data_list[]?; (.rotation // 0)==0)' candidate-streams.json >/dev/null
echo 'HDR_BASE_SIGNAL dimensions=1080x1920 bit_depth=10 HLG_BT2020=PASS no_upscale=PASS'
n="$(wc -l < source.pts)"
(( n > 0 ))
[[ "$(wc -l < candidate.pts)" == "$n" ]]
paste source.pts candidate.pts | awk 'NR==1{x=$1;y=$2}{d=($1-x)-($2-y);if(d<0)d=-d;if(d>max)max=d} END{printf "HDR_PTS frames=%d max_relative_drift_s=%.9f\n",NR,max;if(max>0.005)exit 1}'
awk -v a="$(jq -r '.format.duration' source-streams.json)" \
    -v b="$(jq -r '.format.duration' candidate-streams.json)" \
    'BEGIN{d=a-b;if(d<0)d=-d;printf "HDR_DURATION source=%s candidate=%s\n",a,b;exit(d>0.15)}'
ffmpeg -hide_banner -nostdin -v error -xerror -threads 2 -i "$out" -map 0:v:0 -map '0:a?' -f null -
a="$(stat -c %s "$src")"; b="$(stat -c %s "$out")"
if (( b < a )); then echo 'HDR_SIZE_GATE smaller_candidate'
else echo 'HDR_SIZE_GATE keep_original_no_gain'; fi
printf '%s\n' "$hash" | sha256sum -c -
sha256sum "$out"
echo 'HDR_DISPOSITION keep_original_until_full_HDR_metadata_and_Immich_playback_verified'
echo 'HDR_PILOT_COMPLETE base_layer_only; no full HDR acceptance'
