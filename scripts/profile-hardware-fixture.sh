#!/usr/bin/env bash
# Prepare one explicitly derived, public-domain SDR benchmark input.
# This is not a production conversion profile and never replaces the source.
set -euo pipefail
export LC_ALL=C
if [[ $# != 2 ]]; then
  echo "Usage: $0 PINNED_WATERFALL.mp4 NEW_FIXTURE.mp4" >&2; exit 2
fi
src=$(realpath "$1")
dst=$(realpath -m "$2")
[[ -f "$src" && ! -e "$dst" && ! -L "$2" && "$src" != "$dst" && -d $(dirname "$dst") ]]
for tool in ffmpeg ffprobe jq timeout sha1sum sha256sum stat; do command -v "$tool" >/dev/null; done
# Verify the exact public fixture even inside the network-isolated container.
size=$(stat -c %s "$src")
blob=$( { printf 'blob %s\0' "$size"; cat "$src"; } | sha1sum | cut -d' ' -f1 )
[[ "$size" == 56464866 && "$blob" == f85f8b0741f7f778a3f082f6ef22113a5a309196 ]] || { echo 'B4_FIXTURE_FAIL source identity'; exit 1; }
source_hash=$(sha256sum "$src")
work=$(mktemp -d "$(dirname "$dst")/.b4-fixture.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
# The known public original is a rotated full-range BT.709 4K clip.
# Explicitly normalize display orientation and range in a new video-only copy.
source=$(ffprobe -v error -show_streams -of json "$src")
jq -e '[.streams[] | select(.codec_type=="video")] | length==1 and
  (.[0] | .width==3840 and .height==2160 and .pix_fmt=="yuvj420p" and
    .color_range=="pc" and .color_space=="bt709" and .color_transfer=="bt709" and
    .color_primaries=="bt709" and
    ([.side_data_list[]? | select(.side_data_type=="Display Matrix") | .rotation] |
      length==1 and (.[0]==90 or .[0]==-90)))' <<< "$source" >/dev/null
# JSON retains frame boundaries; reject missing/non-numeric timestamps.
pts() {
  ffprobe -v error -select_streams v:0 -show_frames \
    -show_entries frame=best_effort_timestamp_time -of json "$1" |
    jq -er '.frames | if length==0 then error("no frames") else
      .[] | .best_effort_timestamp_time |
      if type=="string" and test("^-?[0-9]+([.][0-9]+)?$") then . else error("invalid PTS") end
      end'
}
pts "$src" > "$work/source.pts"
[[ $(wc -l < "$work/source.pts") == 309 ]]
ffmpeg -version | sed -n '1p'
timeout 600 ffmpeg -hide_banner -nostdin -v error -xerror -filter_threads 2 \
  -i "$src" -map 0:v:0 -map_metadata -1 -map_chapters -1 -an -sn -dn \
  -vf 'scale=iw:ih:in_range=pc:out_range=tv:flags=lanczos,setsar=1,format=yuv420p' \
  -c:v libx264 -preset fast -crf 16 -threads 4 -pix_fmt yuv420p \
  -color_range tv -colorspace bt709 -color_trc bt709 -color_primaries bt709 \
  -fps_mode passthrough -enc_time_base demux -movflags +faststart "$work/fixture.mp4"
meta=$(ffprobe -v error -show_streams -of json "$work/fixture.mp4")
jq -e '(.streams|length)==1 and (.streams[0] |
  .codec_type=="video" and .codec_name=="h264" and .width==2160 and .height==3840 and
  .pix_fmt=="yuv420p" and .color_range=="tv" and .color_space=="bt709" and
  .color_transfer=="bt709" and .color_primaries=="bt709" and
  .sample_aspect_ratio=="1:1" and ((.side_data_list // [])|length)==0)' <<< "$meta" >/dev/null
pts "$work/fixture.mp4" > "$work/output.pts"
[[ $(wc -l < "$work/output.pts") == 309 ]]
paste "$work/source.pts" "$work/output.pts" |
  awk 'NR==1{x=$1;y=$2}{d=($1-x)-($2-y);if(d<0)d=-d;if(d>0.005)bad=1}END{exit bad}'
ffmpeg -hide_banner -nostdin -v error -xerror -threads 2 -i "$work/fixture.mp4" -map 0:v:0 -f null -
printf '%s\n' "$source_hash" | sha256sum -c -
# Publish only after all gates passed, in the same filesystem.
[[ ! -e "$dst" && ! -L "$dst" ]]
mv -n "$work/fixture.mp4" "$dst"
[[ ! -e "$work/fixture.mp4" ]]
printf 'B4_FIXTURE_READY dimensions=2160x3840 codec=h264 frames=309 range=tv source_blob=%s bytes=%s pts_decode=PASS\n' "$blob" "$(stat -c %s "$dst")"
sha256sum "$dst"
