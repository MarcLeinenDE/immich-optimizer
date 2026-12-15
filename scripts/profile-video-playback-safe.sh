#!/bin/sh
# User-side research guard; no server access, credentials or runtime changes.
# Snapshot must be supplied by the administrator for this exact server/policy.
# Required policy only, both input and output inspected by the caller.
set -eu
[ "$#" -eq 2 ] || exit 2
policy=$1
media=$2
if [ ! -f "$policy" ] || [ ! -r "$policy" ] || [ ! -f "$media" ]; then
    echo "PLAYBACK_POLICY_KEEP missing_snapshot_or_media"
    exit 2
fi
if ! filetype=$(exiftool -s3 -FileType "$media" 2>/dev/null); then
    exit 2
fi
case "$media:$filetype" in
    *.mp4:MP4) container=mp4 ;;
    *.mov:MOV) container=mov ;;
    *) echo "PLAYBACK_POLICY_KEEP uncertain_container"; exit 2 ;;
esac
if ! info=$(ffprobe -v error -show_streams -show_format -of json "$media"); then
    exit 2
fi
# Strict versioned subset, never the full administrative configuration.
if ! printf '%s' "$info" | jq -e --slurpfile policy "$policy" --arg container "$container" '
    def strarray: type=="array" and all(.[]; type=="string");
    $policy[0] as $p |
    [.streams[]|select(.codec_type=="video")] as $v |
    [.streams[]|select(.codec_type=="audio")] as $a |
    ($policy|length)==1 and
    ($p | type=="object" and
      (keys == ["acceptedAudioCodecs","acceptedContainers","acceptedVideoCodecs","schema","serverVersion","transcode"]) and
      .schema==1 and .serverVersion=="3.4.2" and .transcode=="required" and
      (.acceptedVideoCodecs|strarray) and (.acceptedAudioCodecs|strarray) and
      (.acceptedContainers|strarray)) and
    (.format.format_name=="mov,mp4,m4a,3gp,3g2,mj2") and
    (.streams|type=="array") and
    ($v|length)==1 and ($a|length)<=1 and
    all(.streams[]; .codec_type=="video" or .codec_type=="audio") and
    ($v[0].disposition.attached_pic==0) and
    ($v[0].width|type=="number" and .>0) and
    ($v[0].height|type=="number" and .>0) and
    ($v[0].pix_fmt=="yuv420p" or $v[0].pix_fmt=="yuvj420p") and
    ($v[0].codec_name=="h264" or $v[0].codec_name=="hevc") and
    (($p.acceptedVideoCodecs|index($v[0].codec_name))!=null) and
    (all($a[]; .codec_name as $c | ($p.acceptedAudioCodecs|index($c))!=null)) and
    ($container=="mp4" or ($p.acceptedContainers|index($container))!=null)
' >/dev/null; then
    echo "PLAYBACK_POLICY_KEEP rejected_or_unknown"
    exit 10
fi
echo "PLAYBACK_POLICY_ALLOW required_direct_candidate"
