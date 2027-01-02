#!/usr/bin/env bash
# Reproducible minimal LGPLv3 Windows x64 FFmpeg runtime build script for VibeSync Stage 6.
#
# Status: BUILD SPECIFICATION / SCRIPT — NOT YET EXECUTED ON THIS WINDOWS DEV HOST
# (requires Linux/WSL2/Docker/MSYS2 with x86_64-w64-mingw32-gcc, make, nasm, pkg-config,
# and optional zlib). Do NOT redistribute the BtbN dev bundle under .tools/ffmpeg/.
#
# Usage (from Linux/WSL2/CI container with mingw-w64 cross-toolchain):
#   FFMPEG_TARBALL=/path/to/ffmpeg-8.1.4.tar.xz \
#   FFMPEG_TARBALL_SHA256=<official-sha256-from-ffmpeg.org> \
#   ./scripts/build-ffmpeg-lgpl.sh /path/to/output-runtime
#
# Optional: set ENABLE_ZLIB=1 if static/shared zlib for compressed-header MKV tracks
# is required and zlib's license notice is bundled. Keep disabled unless tested.
#
# Outputs (into <output-runtime>/):
#   ffmpeg.exe, ffprobe.exe, avcodec-*.dll, avformat-*.dll, avfilter-*.dll,
#   avutil-*.dll, swresample-*.dll (and swscale-*.dll if emitted),
#   COPYING.LGPLv3, BUILD_CONFIG.txt, NOTICE.txt, SHA256SUMS.txt
# Does NOT build or emit ffplay.exe, GPL code, nonfree code, or external codecs.

set -euo pipefail

FFMPEG_VERSION="${FFMPEG_VERSION:-8.1.4}"
FFMPEG_TAG="${FFMPEG_TAG:-n${FFMPEG_VERSION}}"
FFMPEG_TARBALL="${FFMPEG_TARBALL:-}"
FFMPEG_TARBALL_SHA256="${FFMPEG_TARBALL_SHA256:-}"
OUT_DIR="${1:-}"
CROSS_PREFIX="${CROSS_PREFIX:-x86_64-w64-mingw32-}"
ENABLE_ZLIB="${ENABLE_ZLIB:-0}"
JOBS="${JOBS:-$(nproc 2>/dev/null || echo 4)}"

if [[ -z "${OUT_DIR}" ]]; then
  echo "Usage: $0 <output-dir>" >&2
  exit 2
fi
if [[ -z "${FFMPEG_TARBALL}" || ! -f "${FFMPEG_TARBALL}" ]]; then
  echo "ERROR: Set FFMPEG_TARBALL to a verified local ffmpeg-${FFMPEG_VERSION}.tar.xz (download from https://ffmpeg.org/releases/ and verify PGP signature)." >&2
  exit 2
fi
if [[ -z "${FFMPEG_TARBALL_SHA256}" ]]; then
  echo "ERROR: Set FFMPEG_TARBALL_SHA256 to the verified SHA-256 of FFMPEG_TARBALL." >&2
  exit 2
fi

for tool in "${CROSS_PREFIX}gcc" make nasm sha256sum tar xz; do
  command -v "${tool}" >/dev/null 2>&1 || { echo "ERROR: Missing required build tool: ${tool}" >&2; exit 2; }
done

ACTUAL_SHA="$(sha256sum "${FFMPEG_TARBALL}" | awk '{print $1}')"
if [[ "${ACTUAL_SHA,,}" != "${FFMPEG_TARBALL_SHA256,,}" ]]; then
  echo "ERROR: SHA-256 mismatch for ${FFMPEG_TARBALL}: got ${ACTUAL_SHA}, expected ${FFMPEG_TARBALL_SHA256}" >&2
  exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT
SRC="${WORK}/src"
BUILD="${WORK}/build"
STAGE="${WORK}/prefix"
mkdir -p "${SRC}" "${BUILD}" "${STAGE}" "${OUT_DIR}"

tar -xJf "${FFMPEG_TARBALL}" -C "${SRC}" --strip-components=1

# Component allowlist audited directly against:
#   backend/internal/compat/ffmpeg.go
#   backend/internal/compat/audio.go
#   backend/internal/compat/subtitles.go
# Notes:
# - framemd5 muxer is REQUIRED by probeActualSeekPTS (-f framemd5 pipe:1).
# - mp3, mp3float, and native opus decoders support multi-audio MKVs without libmp3lame/libopus.
# - webvtt encoder/muxer + srt/ass/ssa/webvtt/mov_text/text decoders handle embedded text subtitles.
# - aresample/aformat/anull filters + swresample handle -ac 2 -ar 48000 AAC conversion.
# - NO video encoders, NO libx264/libx265, NO libopenh264, NO libass, NO network protocols, NO ffplay.
CONFIGURE_FLAGS=(
  --prefix="${STAGE}"
  --arch=x86_64
  --target-os=mingw32
  --cross-prefix="${CROSS_PREFIX}"
  --enable-version3
  --enable-shared
  --disable-static
  --disable-debug
  --disable-gpl
  --disable-nonfree
  --disable-network
  --disable-autodetect
  --disable-everything
  --disable-programs
  --enable-ffmpeg
  --enable-ffprobe
  --disable-doc
  --disable-htmlpages
  --disable-manpages
  --disable-podpages
  --disable-txtpages
  --disable-avdevice
  --disable-w32threads
  --enable-pthreads
  --enable-swresample
  --enable-avfilter
  --enable-protocol=file,pipe
  --enable-demuxer=matroska,mov,srt,ass,webvtt
  --enable-muxer=hls,mp4,webvtt,framemd5
  --enable-decoder=h264,eac3,ac3,dca,aac,mp3,mp3float,opus,subrip,srt,ass,ssa,webvtt,mov_text,text
  --enable-encoder=aac,webvtt
  --enable-parser=h264,aac,ac3,dca,opus,mpegaudio
  --enable-bsf=aac_adtstoasc,extract_extradata
  --enable-filter=aresample,aformat,anull
  --extra-version=vibesync-lgpl
)

if [[ "${ENABLE_ZLIB}" == "1" ]]; then
  CONFIGURE_FLAGS+=(--enable-zlib)
fi

cd "${BUILD}"
"${SRC}/configure" "${CONFIGURE_FLAGS[@]}"
make -j"${JOBS}"
make install

cp -f "${STAGE}/bin/ffmpeg.exe" "${OUT_DIR}/"
cp -f "${STAGE}/bin/ffprobe.exe" "${OUT_DIR}/"
cp -f "${STAGE}/bin/"*.dll "${OUT_DIR}/"
if [[ -f "${OUT_DIR}/ffplay.exe" ]]; then
  echo "ERROR: ffplay.exe must not be emitted." >&2
  exit 1
fi
cp -f "${SRC}/COPYING.LGPLv3" "${OUT_DIR}/COPYING.LGPLv3"

{
  echo "FFmpeg upstream version: ${FFMPEG_VERSION} (tag ${FFMPEG_TAG})"
  echo "Source tarball SHA-256: ${ACTUAL_SHA}"
  echo "Cross-compiler: $("${CROSS_PREFIX}gcc" --version | head -n 1)"
  echo "ENABLE_ZLIB: ${ENABLE_ZLIB}"
  echo "Configure flags:"
  printf '  %s\n' "${CONFIGURE_FLAGS[@]}"
} > "${OUT_DIR}/BUILD_CONFIG.txt"

cat > "${OUT_DIR}/NOTICE.txt" <<EOF
VibeSync FFmpeg Compatibility Runtime (Minimal LGPLv3 Build)

Upstream source: FFmpeg ${FFMPEG_VERSION} (tag ${FFMPEG_TAG})
Source tarball SHA-256: ${ACTUAL_SHA}
License: GNU Lesser General Public License v3.0 (see COPYING.LGPLv3).
Build flags: see BUILD_CONFIG.txt.

This directory contains dynamically linked FFmpeg shared libraries (DLLs) so
users may replace them with compatible rebuilt versions under the LGPLv3.
Complete corresponding source code, build scripts, and version provenance must
accompany any public redistribution (or be provided via written offer compliant
with LGPLv3 Section 4(d) / Section 6).

Patent notice: Software license compliance (LGPLv3) does NOT grant patent
licenses for codecs such as H.264/AVC, AAC, AC-3, E-AC-3, DTS, or MP3. Obtain
qualified legal review before any public or commercial redistribution.
EOF

(
  cd "${OUT_DIR}"
  sha256sum ffmpeg.exe ffprobe.exe *.dll COPYING.LGPLv3 BUILD_CONFIG.txt NOTICE.txt | sort > SHA256SUMS.txt
)

echo "Built minimal LGPLv3 FFmpeg runtime into ${OUT_DIR}"
ls -lh "${OUT_DIR}"
