#!/bin/sh
# Research gate for ordinary MP4/MOV encoding. Known projection metadata or
# uncertain inspection must retain the original. Not a complete 360 detector.
set -eu
[ "$#" -eq 1 ] && [ -f "$1" ] || exit 2
if ! info=$(exiftool -j -G1 -a -s -FileType -ProjectionType -Spherical -Stitched \
    -XMP-GSpherical:all -XMP-GPano:all -Warning -Error "$1" 2>&1); then
    echo "VIDEO_PROJECTION_KEEP inspection_failed"
    exit 2
fi
# Explicit signal for the regression fixture: a known projection field must
# cause rejection even if another SDR gate would independently reject it.
if printf '%s' "$info" | jq -e 'type=="array" and length==1 and
    (.[0] | keys | any(test(":(ProjectionType|Spherical|Stitched)$|^XMP-(GSpherical|GPano):")))' >/dev/null; then
    echo "VIDEO_PROJECTION_KEEP detected"
    exit 10
fi
if ! printf '%s' "$info" | jq -e 'type=="array" and length==1 and
    (.[0] | (."File:FileType"=="MP4" or ."File:FileType"=="MOV") and
    ((keys - ["SourceFile","File:FileType"]) | length==0))' >/dev/null; then
    echo "VIDEO_PROJECTION_KEEP uncertain"
    exit 2
fi
