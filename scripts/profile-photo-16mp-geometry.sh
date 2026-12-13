#!/bin/sh
# Research-only JPEG pixel geometry. No decoding, metadata or conversion.
set -eu
[ "$#" -eq 2 ] || { echo 'usage: profile-photo-16mp-geometry.sh WIDTH HEIGHT' >&2; exit 2; }
# Pass arguments as data, not awk program text or command-line assignments.
# JPEG SOF dimensions are positive 16-bit integers. Reject unknown geometry.
LC_ALL=C JPEG_WIDTH="$1" JPEG_HEIGHT="$2" awk 'BEGIN {
    width=ENVIRON["JPEG_WIDTH"]; height=ENVIRON["JPEG_HEIGHT"]
    if (width !~ /^[1-9][0-9]*$/ || height !~ /^[1-9][0-9]*$/ ||
        width+0 > 65535 || height+0 > 65535) exit 2
    w=width+0; h=height+0; cap=16000000
    x=w; y=h
    if (w*h > cap) {
        scale=sqrt(cap/(w*h))
        x=int(w*scale); y=int(h*scale)
    }
    if (x<1 || y<1 || x>w || y>h || x*y>cap) exit 2
    printf "%dx%d\n", x, y
}'
