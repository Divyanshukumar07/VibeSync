#!/usr/bin/env bash
# Reproducible minimal LGPLv3 Windows x64 FFmpeg runtime build script for VibeSync Stage 6.
#
# Supports BOTH:
#   - Native MSYS2 UCRT64 on Windows (set CROSS_PREFIX="")
#   - Linux / WSL2 / Docker cross-compile (default CROSS_PREFIX="x86_64-w64-mingw32-")
#
# Usage:
#   FFMPEG_TARBALL=/path/to/ffmpeg-8.1.4.tar.xz \
#   FFMPEG_TARBALL_SHA256=8155bdaf6640bfcec206d543a152832d1737a225eb64edf7d9e4f912f0f04bac \
#   CROSS_PREFIX="" \
#   ./scripts/build-ffmpeg-lgpl.sh /path/to/output-runtime
#
# Optional:
#   THREADS=w32threads (default; zero libwinpthread-1.dll dependency on Windows) or pthreads
#   ENABLE_ZLIB=0 (default) or 1 (only if compressed-header MKVs require zlib; bundle zlib notice)
#
# Outputs (into <output-runtime>/):
#   ffmpeg.exe, ffprobe.exe, emitted FFmpeg *.dll,
#   COPYING.LGPLv3, COPYING.GPLv3 (reference text for LGPLv3 §0),
#   BUILD_CONFIG.txt, TOOLCHAIN_MANIFEST.txt, NOTICE.txt, SHA256SUMS.txt
# Never builds or emits ffplay.exe, GPL code, nonfree code, or external third-party codecs.

set -euo pipefail

FFMPEG_VERSION="${FFMPEG_VERSION:-8.1.4}"
FFMPEG_TAG="${FFMPEG_TAG:-n${FFMPEG_VERSION}}"
FFMPEG_TARBALL="${FFMPEG_TARBALL:-}"
FFMPEG_TARBALL_SHA256="${FFMPEG_TARBALL_SHA256:-}"
OUT_DIR="${1:-}"
# Default to native toolchain under MSYS2/MinGW; cross-prefix otherwise.
if [[ -z "${CROSS_PREFIX+x}" ]]; then
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*) CROSS_PREFIX="" ;;
    *) CROSS_PREFIX="x86_64-w64-mingw32-" ;;
  esac
elif [[ "${CROSS_PREFIX}" == "native" ]]; then
  CROSS_PREFIX=""
fi
THREADS="${THREADS:-w32threads}"
ENABLE_ZLIB="${ENABLE_ZLIB:-0}"
JOBS="${JOBS:-$(nproc 2>/dev/null || echo 4)}"
CC_BIN="${CROSS_PREFIX}gcc"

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

for tool in "${CC_BIN}" make nasm sha256sum tar xz; do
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
# - w32threads avoids linking libwinpthread-1.dll on Windows.
# - NO video encoders, NO libx264/libx265, NO libopenh264, NO libass, NO network protocols, NO ffplay.
CONFIGURE_FLAGS=(
  --prefix="${STAGE}"
  --arch=x86_64
  --target-os=mingw32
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
  --enable-swresample
  --enable-avfilter
  --enable-protocol=file,pipe
  --enable-demuxer=matroska,mov,srt,ass,webvtt
  --enable-muxer=hls,mp4,webvtt,framemd5
  --enable-decoder=h264,eac3,ac3,dca,aac,mp3,mp3float,opus,subrip,srt,ass,ssa,webvtt,movtext,text
  --enable-encoder=aac,webvtt
  --enable-parser=h264,aac,ac3,dca,opus,mpegaudio
  --enable-bsf=aac_adtstoasc,extract_extradata
  --enable-filter=aresample,aformat,anull
  --extra-version=vibesync-lgpl
)

if [[ -n "${CROSS_PREFIX}" ]]; then
  CONFIGURE_FLAGS+=(--cross-prefix="${CROSS_PREFIX}")
else
  # Native MSYS2 UCRT64: override FFmpeg's default x86_64-w64-mingw32-* tool prefix.
  # Wrap windres with --preprocessor=gcc for reliable preprocessing under MSYS2.
  WINDRES_WRAP="${WORK}/windres-wrap.sh"
  cat > "${WINDRES_WRAP}" <<'WREOF'
#!/usr/bin/env bash
exec windres --use-temp-file --preprocessor=gcc --preprocessor-arg=-E --preprocessor-arg=-xc-header --preprocessor-arg=-DRC_INVOKED "$@"
WREOF
  chmod +x "${WINDRES_WRAP}"
  printf '1 VERSIONINFO\nBEGIN\nEND\n' > "${WORK}/wr-smoke.rc"
  "${WINDRES_WRAP}" -I"${SRC}" -o "${WORK}/wr-smoke.o" "${WORK}/wr-smoke.rc"
  rm -f "${WORK}/wr-smoke.rc" "${WORK}/wr-smoke.o"
  CONFIGURE_FLAGS+=(
    --cc=gcc
    --cxx=g++
    --ar=ar
    --nm=nm
    --ranlib=ranlib
    --strip=strip
    --windres="${WINDRES_WRAP}"
    --pkg-config=pkg-config
    --extra-ldflags=-static-libgcc
  )
fi
if [[ "${THREADS}" == "w32threads" ]]; then
  CONFIGURE_FLAGS+=(--enable-w32threads --disable-pthreads)
else
  CONFIGURE_FLAGS+=(--disable-w32threads --enable-pthreads)
fi
if [[ "${ENABLE_ZLIB}" == "1" ]]; then
  CONFIGURE_FLAGS+=(--enable-zlib)
fi

cd "${BUILD}"
"${SRC}/configure" "${CONFIGURE_FLAGS[@]}"
if [[ -z "${CROSS_PREFIX}" ]]; then
  grep -Eq '^CC=gcc$' ffbuild/config.mak || { echo "ERROR: configure did not select native gcc" >&2; grep -E '^(CC|AR|NM|RANLIB|WINDRES)=' ffbuild/config.mak || true; exit 1; }
  grep -Eq '^AR=ar$' ffbuild/config.mak || { echo "ERROR: configure did not select native ar" >&2; grep -E '^(CC|AR|NM|RANLIB|WINDRES)=' ffbuild/config.mak || true; exit 1; }
  if grep -Eq '^(CC|AR|NM|NM_CMD|RANLIB|STRIP|WINDRES)=.*x86_64-w64-mingw32-' ffbuild/config.mak; then
    echo "ERROR: configure unexpectedly selected cross-prefix tools in native mode" >&2
    grep -E '^(CC|AR|NM|NM_CMD|RANLIB|STRIP|WINDRES)=' ffbuild/config.mak || true
    exit 1
  fi
fi
CONFIG_H="config.h"
[[ -f "${CONFIG_H}" ]] || CONFIG_H="ffbuild/config.h"
grep -Eq '^#define CONFIG_GPL 0$' "${CONFIG_H}" || { echo "ERROR: GPL must remain disabled" >&2; exit 1; }
grep -Eq '^#define CONFIG_NONFREE 0$' "${CONFIG_H}" || { echo "ERROR: nonfree must remain disabled" >&2; exit 1; }
grep -Eq '^#define CONFIG_VERSION3 1$' "${CONFIG_H}" || { echo "ERROR: LGPLv3 must be enabled" >&2; exit 1; }
CONFIG_COMP="config_components.h"
[[ -f "${CONFIG_COMP}" ]] || CONFIG_COMP="ffbuild/config_components.h"
for sym in CONFIG_MOVTEXT_DECODER CONFIG_EAC3_DECODER CONFIG_AC3_DECODER CONFIG_DCA_DECODER CONFIG_OPUS_DECODER CONFIG_MP3_DECODER CONFIG_AAC_ENCODER CONFIG_WEBVTT_ENCODER CONFIG_HLS_MUXER CONFIG_FRAMEMD5_MUXER; do
  grep -Eq "^#define ${sym} 1$" "${CONFIG_COMP}" 2>/dev/null || grep -Eq "^#define ${sym} 1$" "${CONFIG_H}" || { echo "ERROR: required component ${sym} was not enabled" >&2; exit 1; }
done
make -j"${JOBS}"
make install

rm -f "${OUT_DIR}/ffmpeg.exe" "${OUT_DIR}/ffprobe.exe" "${OUT_DIR}/"*.dll
cp -f "${STAGE}/bin/ffmpeg.exe" "${OUT_DIR}/"
cp -f "${STAGE}/bin/ffprobe.exe" "${OUT_DIR}/"
cp -f "${STAGE}/bin/"*.dll "${OUT_DIR}/"
if [[ -f "${OUT_DIR}/ffplay.exe" ]]; then
  echo "ERROR: ffplay.exe must not be emitted." >&2
  exit 1
fi
# Bundle libwinpthread-1.dll + its license if any emitted binary imports it (POSIX-threaded GCC libgcc).
if command -v objdump >/dev/null 2>&1 || command -v "${CROSS_PREFIX}objdump" >/dev/null 2>&1; then
  OD_BIN="${CROSS_PREFIX}objdump"
  [[ -z "${CROSS_PREFIX}" ]] && OD_BIN="objdump"
  if "${OD_BIN}" -p "${OUT_DIR}/"*.dll "${OUT_DIR}/"*.exe 2>/dev/null | grep -qi 'libwinpthread-1\.dll'; then
    WP_DLL="$(command -v libwinpthread-1.dll 2>/dev/null || find /ucrt64/bin /usr/x86_64-w64-mingw32 -name 'libwinpthread-1.dll' 2>/dev/null | head -n 1 || true)"
    if [[ -n "${WP_DLL}" && -f "${WP_DLL}" ]]; then
      cp -f "${WP_DLL}" "${OUT_DIR}/libwinpthread-1.dll"
      if [[ -f /ucrt64/share/licenses/winpthreads/COPYING ]]; then
        cp -f /ucrt64/share/licenses/winpthreads/COPYING "${OUT_DIR}/COPYING.winpthreads.txt"
      fi
    fi
  fi
fi
cp -f "${SRC}/COPYING.LGPLv3" "${OUT_DIR}/COPYING.LGPLv3"
if [[ -f "${SRC}/COPYING.GPLv3" ]]; then
  cp -f "${SRC}/COPYING.GPLv3" "${OUT_DIR}/COPYING.GPLv3"
fi

{
  echo "FFmpeg upstream version: ${FFMPEG_VERSION} (tag ${FFMPEG_TAG})"
  echo "Source tarball SHA-256: ${ACTUAL_SHA}"
  echo "Cross-prefix: ${CROSS_PREFIX:-<native>}"
  echo "Threads: ${THREADS}"
  echo "ENABLE_ZLIB: ${ENABLE_ZLIB}"
  echo "Configure flags:"
  printf '  %s\n' "${CONFIGURE_FLAGS[@]}"
  echo ""
  echo "config.h license & network flags:"
  grep -E '^#define CONFIG_(GPL|NONFREE|VERSION3|NETWORK|ZLIB|W32THREADS|PTHREADS|AVDEVICE|SWSCALE|FFPLAY) ' "${BUILD}/${CONFIG_H}" || true
} > "${OUT_DIR}/BUILD_CONFIG.txt"

{
  echo "Build timestamp (UTC): $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "Compiler: $("${CC_BIN}" --version | head -n 1)"
  echo "Assembler: $(nasm --version | head -n 1)"
  echo "Make: $(make --version | head -n 1)"
  echo "Uname: $(uname -srmo)"
  if command -v pacman >/dev/null 2>&1; then
    echo "MSYS2 packages:"
    pacman -Q make nasm pkgconf diffutils mingw-w64-ucrt-x86_64-gcc mingw-w64-ucrt-x86_64-binutils mingw-w64-ucrt-x86_64-headers mingw-w64-ucrt-x86_64-crt mingw-w64-ucrt-x86_64-libgcc mingw-w64-ucrt-x86_64-winpthreads 2>/dev/null || true
  fi
} > "${OUT_DIR}/TOOLCHAIN_MANIFEST.txt"

cat > "${OUT_DIR}/NOTICE.txt" <<EOF
VibeSync FFmpeg Compatibility Runtime (Minimal LGPLv3 Build)

Upstream source: FFmpeg ${FFMPEG_VERSION} (tag ${FFMPEG_TAG})
Source tarball SHA-256: ${ACTUAL_SHA}
License: GNU Lesser General Public License v3.0 (see COPYING.LGPLv3; COPYING.GPLv3
is included solely as the reference text incorporated by LGPLv3 Section 0 — this
build is configured with --disable-gpl --disable-nonfree --enable-version3).
Build configuration: BUILD_CONFIG.txt
Toolchain manifest: TOOLCHAIN_MANIFEST.txt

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
  FILES=(ffmpeg.exe ffprobe.exe *.dll COPYING.LGPLv3 BUILD_CONFIG.txt TOOLCHAIN_MANIFEST.txt NOTICE.txt)
  [[ -f COPYING.GPLv3 ]] && FILES+=(COPYING.GPLv3)
  [[ -f COPYING.winpthreads.txt ]] && FILES+=(COPYING.winpthreads.txt)
  sha256sum "${FILES[@]}" | sort > SHA256SUMS.txt
)

echo "Built minimal LGPLv3 FFmpeg runtime into ${OUT_DIR}"
ls -lh "${OUT_DIR}"
