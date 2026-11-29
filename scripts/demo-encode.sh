#!/usr/bin/env bash
# Encodes frames recorded by web/e2e/demo_test.go into an MP4 (real time) and
# a GIF (optionally sped up).
#
#   scripts/demo-encode.sh <frames-dir> <out-basename> [gif-speed] [gif-width] [gif-fps] [gif-colours]
#
# Needs ffmpeg (FFMPEG=/path/to/ffmpeg to override).
set -euo pipefail
dir=$1
out=$2
speed=${3:-1.5}
width=${4:-1100}
fps=${5:-15}
colours=${6:-256}
ff=${FFMPEG:-ffmpeg}

# MP4: each frame lasts as long as it was on screen; constant 30 fps output.
"$ff" -hide_banner -loglevel error -y -f concat -safe 0 -i "$dir/frames.txt" \
	-vf "fps=30,format=yuv420p" -c:v libx264 -preset slow -crf 20 -movflags +faststart \
	"$out.mp4"

# GIF: sped up, scaled, one shared palette.
"$ff" -hide_banner -loglevel error -y -f concat -safe 0 -i "$dir/frames.txt" \
	-vf "setpts=PTS/$speed,fps=$fps,scale=$width:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=$colours:stats_mode=diff[p];[b][p]paletteuse=dither=bayer:bayer_scale=4:diff_mode=rectangle" \
	"$out.gif"

ls -l "$out.mp4" "$out.gif"
