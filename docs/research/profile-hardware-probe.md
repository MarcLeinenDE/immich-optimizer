# B4 target hardware probe (research only)

The goal is to verify the actual Intel render device and HEVC encoder on the intended Unraid board, not infer support from a CPU model or FFmpeg encoder list. Do not mount any original library, access Immich, run an optimizer service, or use production media. No unattended installation or driver changes. The test script is independent of the product tasks.

## Run conditions

- Record CPU/iGPU identity on the actual host (e.g. `lscpu`, `lspci -nnk` for the display device, and Unraid/kernel version), the exact container image digest, render node, driver version and any media-driver installation. Confirm the mapped render device belongs to Intel; `--device` and the supplementary numeric render group must be appropriate for this host.
- The current Dockerfile provides FFmpeg, vainfo and Mesa VA drivers; it does not explicitly install an Intel media-driver package. Actual QSV/VAAPI capability and the necessary Intel driver must be verified, not assumed. The probe does not install drivers or try privileged mode.
- Use exactly the same independently verified public benchmark file for each run. `scripts/profile-hardware-fixture.sh` accepts only the pinned public-domain waterfall original (Immich test-assets commit `2228520c31c6cbc8df69698e129e308b9fc59c96`, video Git blob `f85f8b0741f7f778a3f082f6ef22113a5a309196`, 56464866 bytes). The original is rotated full-range BT.709, so plain stream copy is not sufficient. The separate derived fixture physically applies display rotation, explicitly scales full to limited range, encodes H.264 CRF16, drops audio/data/metadata only from the test derivative and requires 2160x3840, BT.709, yuv420p, tv, square pixels, 309 frames, no stream side data, relative PTS within 5 ms, complete decode and unchanged original SHA256. This is a benchmark derivative, not a production replacement. Use the artifact SHA256SUMS to verify the identical input on the target host.
- Run in a disposable container built from the intended optimizer commit, no network, only the read-only script/fixture mounts and specific render device; temporary output under /tmp is cleaned on exit. This is not a request to change the currently running installation.

Example, after preparing the isolated local image and fixture (substitute the actual paths and render node):

```bash
node=/dev/dri/renderD128
gid=$(stat -c %g "$node")
docker run --rm --network none \
  --device "$node" --group-add "$gid" \
  -v "$PWD/scripts/profile-hardware-probe.sh:/probe.sh:ro" \
  -v "$PWD/b4-fixtures:/fixtures:ro" \
  --entrypoint bash immich-optimizer:photo-pilot \
  /probe.sh /fixtures/sdr-video-only.mp4 qsv "$node"
```

Repeat with `vaapi` if needed and `cpu` as a separately labeled software comparison (omit render-device mapping for CPU). Capture stdout/stderr and the process exit code. The explicit QSV device derives from the Intel VAAPI render device; no implicit change of codec to software. Decode/scale and post-encode validation are software, so throughput is whole encode command wall time, not pure GPU engine speed. Report hardware only when the actual verbose FFmpeg output supports the initialized hardware implementation. Global quality 23, VAAPI QP 23 and x265 CRF 23 are **not equivalent quality scales**. The resulting bitstreams are discarded; the probe reports size/geometry/frame count/relative PTS/color/decode and source identity, not visual equivalence, audio preservation, energy use or production fitness. No gain means keep original, not accept a larger output. Missing/unavailable hardware is BLOCKED, never a successful software fallback. Do not re-run the full media/sync matrix for this probe.

## Local smoke evidence (not hardware acceptance)

2026-12-13: FFmpeg 7.1.5-0+deb13u1, isolated container with no /dev/dri. `bash -n` passed. A generated 320x240, 24 fps, 2 s H.264 SDR clip initially lacked transfer/primaries metadata and was rejected. An independently regenerated clip with explicit BT.709 bitstream metadata passed the input gate (SHA-256 63c8dbe15dd90c64114fe808c5ca400bb5083426c840c41130a4d0ef3388a18f). Both bounds kept 320x240, 48 frames, validated relative PTS/color/decode and source hash. 72,317→83,701 bytes in both CPU runs, correctly classified keep_original. Measured local throughput 32.75/38.02 fps for the two small identical-resolution runs; not meaningful as a target-board benchmark. Both qsv and vaapi returned exit 3 with missing/inaccessible render node, no hardware encode attempted. Actual 4K target-board evidence, quality comparison, performance and Intel driver availability remain open. No product configuration or release changed.

## F132 closure and B4 preparation

CI 49200894998 job 151357967436: six of six B2 server cases PASS, including persisted storage. Direct 4K total 81023524 B, 1080p 44534531 B (-45.035%), 1440p 60628420 B (-25.172%), small AVC 20401558→9404492 B (-53.903%), efficient HEVC 1040708→1040708 B. Stop repeating the B2 campaign. 1080p is the preferred next hardware candidate, not an accepted default. Prior CPU smoke is not target-board evidence. The fixture prep and probe now require explicit limited range, structured complete frame PTS, and exact target dimensions for the prepared 4K input. A focused hosted workflow prepares the reference and runs CPU only as a control, then uploads the video with checksums and probe log. No hardware simulation or silent fallback. The actual board remains a separate blocked gate until accessible. The public fixture is the only input; no production mounts, server, secrets or driver changes. New results remain pending CI.
