# VibeSync FFmpeg Runtime Packaging & Redistribution Specification

> **Status:** **SPECIFICATION + OPT-IN DEV PACKAGING READY — PUBLIC REDISTRIBUTION BLOCKED**
>
> **Important:** The existing `.tools/ffmpeg/` directory on the developer machine is a miscellaneous **BtbN LGPLv3 dev build** (`n8.1.4-43-gfc652537fd-20261223`, `179.44 MB` in `bin/` with dozens of unneeded third-party libraries and `ffplay.exe`). It MUST **NOT** be redistributed as a production-ready runtime. An LGPL configure flag alone is **not** proof of complete legal or patent compliance.

## 1. Exact Runtime Requirements (Audited Against VibeSync Source)

Audited directly against `backend/internal/compat/ffmpeg.go`, `backend/internal/compat/audio.go`, and `backend/internal/compat/subtitles.go`:

| Category | Required Components | Where Used |
|---|---|---|
| **Executables** | `ffmpeg.exe`, `ffprobe.exe` (Windows x64) | `compat.Open()` (never searches `PATH`; skips reparse points) |
| **Excluded executable** | `ffplay.exe` | **Never used** — must be excluded from packaged runtime |
| **Shared DLLs** | FFmpeg `avcodec-*.dll`, `avformat-*.dll`, `avfilter-*.dll`, `avutil-*.dll`, `swresample-*.dll` *(plus `swscale-*.dll` if emitted)* | Dynamically linked so DLLs stay replaceable under LGPLv3 |
| **OS / CRT dependencies** | Windows UCRT (`api-ms-win-crt-*.dll`), `KERNEL32.dll`, `SHELL32.dll`, standard Win32 DLLs | Built into Windows 10/11; no non-OS external DLLs |
| **Demuxers** | `matroska` (MKV/WebM), `mov` (MP4/M4V/QuickTime), `srt`, `ass`, `webvtt` | `ProbeMedia`, `Probe`, `ProbeSubtitles`, `findKeyframe`, `runBatch`, `SubtitleCache.extract` |
| **Video decoder** | `h264` *(stream-copy only — zero video transcoding or encoding)* | `probeActualSeekPTS` (`-c:v copy -f framemd5`), `runBatch` (`-c:v copy`) |
| **Audio decoders** | `eac3`, `ac3`, `dca` (`dts`), `aac`, `mp3`, `mp3float`, `opus` *(all native LGPL FFmpeg decoders; no `libmp3lame` / `libopus` needed)* | `SupportedAudioCodecs` (`ffmpeg.go:49`) & `SupportedMultiAudioCodec` (`audio.go:120`) |
| **Subtitle decoders** | `subrip`, `srt`, `ass`, `ssa`, `webvtt`, `mov_text`, `text` | `SupportedSubtitleCodecs` (`subtitles.go:30`) |
| **Encoders** | `aac` *(stereo 48 kHz 192 kbps AAC-LC)*, `webvtt` *(subtitle extraction to `pipe:1`)* | `runBatch` (`-c:a aac -b:a 192k -ac 2 -ar 48000`), `SubtitleCache.extract` (`-c:s webvtt`) |
| **Muxers** | `hls`, `mp4` *(fMP4 segments)*, `webvtt`, `framemd5` | `runBatch` (`-f hls -hls_segment_type fmp4`), `SubtitleCache.extract` (`-f webvtt`), `probeActualSeekPTS` (`-f framemd5 pipe:1`) |
| **Protocols** | `file`, `pipe` *(strictly `-protocol_whitelist file`; zero network protocols)* | All FFmpeg/FFprobe commands |
| **Parsers** | `h264`, `aac`, `ac3`, `dca`, `opus`, `mpegaudio` | Container parsing and stream-copy packetization |
| **Bitstream filters** | `aac_adtstoasc`, `extract_extradata` | fMP4/AAC muxing & H.264 stream-copy extradata |
| **Audio filters** | `aresample`, `aformat`, `anull` *(via `libavfilter` + `libswresample`)* | `-ac 2 -ar 48000` stereo resampling |
| **FFprobe output formats** | `json`, `csv` | Built into `ffprobe` |
| **Hardware acceleration** | **None assumed** (`cpu` stream-copy + audio-only AAC; no CUDA/AMF/QSV/Vulkan/OpenCL required) | Intentionally omitted to reduce attack surface and deps |
| **FFmpeg version floor** | **FFmpeg >= 6.1** (`libavformat >= 60.16`, matching `ffmpeg` / `ffprobe` major) | Enforced by `compat.ValidateRuntime()` for `-readrate_initial_burst` |

> **Correction vs earlier `MILESTONE_3D_2B.md` draft:** Three components omitted from the earlier draft were caught in this audit and added to `scripts/build-ffmpeg-lgpl.sh`: **`framemd5` muxer** (`ffmpeg.go:760`), **`mp3`/`mp3float`/`opus` native decoders & `mpegaudio`/`opus` parsers** (`audio.go:122`), and **`aresample`/`aformat`/`anull` filters**.

> **Optional `zlib` note:** Matroska files with zlib-compressed headers/subtitles may require `--enable-zlib`. Test real compressed-header MKVs after compiling the minimal build; if enabled, bundle `zlib`'s permissive license text and source provenance.

### Verified Fixture Codecs (`.tools/` Matrix)

| Fixture | Container | Video | Audio | Subtitles |
|---|---|---|---|---|
| `av-ac3.mkv` | `matroska,webm` | `h264` | `ac3` (6 ch, 48 kHz) | — |
| `av-dts.mkv` | `matroska,webm` | `h264` | `dts` (6 ch, 48 kHz) | — |
| `av-eac3-10s.mkv` | `matroska,webm` | `h264` | `eac3` (6 ch, 48 kHz) | — |
| `dual_eac3.mkv` | `matroska,webm` | `h264` | 2× `eac3` (2 ch, 48 kHz) | — |
| `tri_mixed.mkv` | `matroska,webm` | `h264` | `aac`, `eac3`, `ac3` (2 ch, 48 kHz) | `subrip` |
| `eac3-long-sub.mkv` | `matroska,webm` | `h264` | `eac3` (2 ch, 48 kHz) | `subrip`, `ass` |
| `test5.mkv` | `matroska,webm` | `h264` | 2× `aac` (48 kHz / 22.05 kHz) | 8× `subrip` |
| `ddp51.mp4` | `mov,mp4,...` | `h264` | `eac3` (6 ch, 48 kHz) | — |
| `av-direct.webm` | `matroska,webm` | `vp9` *(direct play)* | `opus` (2 ch, 48 kHz) | — |

## 2. Current Developer Runtime (`.tools/ffmpeg` — NOT Approved for Redistribution)

- **Version string:** `ffmpeg version n8.1.4-43-gfc652537fd-20261223` (43 commits past official tag `n8.1.4`)
- **Compiler:** `gcc 16.2.0 (crosstool-NG 1.29.0.36_fbb6372)`
- **Libraries:** `libavutil 60.26.104`, `libavcodec 62.28.104`, `libavformat 62.12.104`, `libavdevice 62.3.104`, `libavfilter 11.14.104`, `libswscale 9.5.104`, `libswresample 6.3.104`
- **Flags:** `--enable-version3 --enable-shared --disable-static` (no `--enable-gpl`, no `--enable-nonfree`), **plus ~40+ excess third-party/hardware libs** (`libopenh264`, `libopencore-amrnb/wb`, `libmp3lame`, `libopus`, `libvpx`, `libaom`, `libdav1d`, `librav1e`, `libsvtav1`, `libvvenc`, `libjxl`, `libwebp`, `libaribb24`, `libaribcaption`, `libass`, `libbluray`, `libplacebo`, `librsvg`, `libshaderc`, `libvmaf`, `libzmq`, `libssh`, `libsrt`, `librist`, `sdl2`, `vulkan`, `cuda-llvm`, `amf`, `opencl`, `libvpl`, `vaapi`, `openal`, `gmp`, `chromaprint`, `libsoxr`, `libsnappy`, etc.).
- **Why NOT cleared for public release:** (1) Dev git snapshot rather than pinned official release tarball with verified PGP/SHA-256; (2) no matching source archive or third-party notice bundle for the ~40+ embedded static third-party libraries; (3) excess codecs/attack surface (`ffplay.exe`, network protocols, hardware stacks, unused encoders).
- **Dev PE import check (`llvm-objdump -p`):** Zero non-OS external DLL imports; `ffmpeg.exe` & `ffprobe.exe` import only Windows system/UCRT DLLs and the 7 FFmpeg shared DLLs.

| File | Size (Bytes) | SHA-256 |
|---|---:|---|
| `avcodec-62.dll` | 94,274,048 | `9ad7e2ee643e53d39d9898f5916488b6bbbbe4ba8e9ea287cc5a016572c9f0cc` |
| `avdevice-62.dll` | 4,950,016 | `550fce8879672b3f57faeeebde535a5666282b9b82ba50de34f3305562b935d5` |
| `avfilter-11.dll` | 32,148,480 | `102017835846202084e801efa5c1bbb310f8d12483902e24f30d3cd6fe8dfd6c` |
| `avformat-62.dll` | 19,948,032 | `92c644ae42648175999774d5ec8af8ff7594edbc6fd7f77227b8c6d1d1571a5c` |
| `avutil-60.dll` | 3,026,944 | `eaf963629a503ea2782e73af8146b6c1c94240744a39dce53a4a0b441bff42b5` |
| `ffmpeg.exe` | 554,496 | `157af4b4b6a651e851141b442ca57edd118b5b05eb41572a9db2f3e7cff0cd1a` |
| `ffplay.exe` *(excluded)* | 19,263,488 | `6b86801fc7ccad70ff7db8b7096a67ea0019b072a0335880f9c38db27299811e` |
| `ffprobe.exe` | 268,800 | `9cdf1a3256994cab397862e376741b009b7f0db978c61758277e8b9edfa57b58` |
| `swresample-6.dll` | 749,568 | `cf0ae299cc47d1e9d4bd0249fb7a4287a07207ef8bea4c2131278a54bfe6dac3` |
| `swscale-9.dll` | 12,972,032 | `b4d4bfbf85b81f1a2fac2550f565c2e112f6a9d8c553263992ff37c258f71340` |
| `LICENSE.txt` (LGPLv3) | 7,651 | `da7eabb7bafdf7d3ae5e9f223aa5bdc1eece45ac569dc21b3b037520b4464768` |

## 3. Minimal Reproducible LGPLv3 Build Strategy & Exact Blocker

- **Pinned upstream release:** Official FFmpeg **`8.1.4`** (tag `n8.1.4`, released November 30, 2026) from `https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.xz` (verify official FFmpeg PGP signature and pass exact `FFMPEG_TARBALL_SHA256` at build time).
- **Automated build script:** `scripts/build-ffmpeg-lgpl.sh` — uses `--enable-version3 --enable-shared --disable-static --disable-gpl --disable-nonfree --disable-network --disable-autodetect --disable-everything --disable-programs --enable-ffmpeg --enable-ffprobe`, emitting only the allowlisted components in Section 1 plus `COPYING.LGPLv3`, `BUILD_CONFIG.txt`, `NOTICE.txt`, and `SHA256SUMS.txt`.
- **Expected third-party deps in minimal build:** **None** when `ENABLE_ZLIB=0` (only standard MinGW-w64 / Windows UCRT runtime libs). If `ENABLE_ZLIB=1` is needed after fixture testing, add `zlib`'s permissive license and exact source archive.
- **EXACT BUILD BLOCKER on current Windows dev host (checked 2027-01-02):**
  - `wsl -l -v`: **WSL is not installed** (`The Windows Subsystem for Linux is not installed`).
  - `docker`: MISSING | `podman`: MISSING | `msys2` (`C:\msys64`): MISSING | `make`: MISSING | `nasm`: MISSING | `yasm`: MISSING | `pkg-config`: MISSING | `perl`: MISSING.
  - Only `C:\Program Files\Git\bin\bash.exe`, `C:\MinGW\bin\gcc.exe`, and `.tools\llvm-mingw-20261215-ucrt-x86_64` exist — insufficient to run FFmpeg's POSIX configure + GNU `make` + `nasm` build cleanly.
- **Path to unblock:** Run `scripts/build-ffmpeg-lgpl.sh` inside a pinned Ubuntu/Debian CI runner (e.g., GitHub Actions with `mingw-w64`, `make`, `nasm`, `xz-utils`), Docker container, or WSL2 VM; verify the resulting runtime passes all Stage 6, multi-audio, subtitle, and clean-environment tests; archive the exact `ffmpeg-8.1.4.tar.xz` + `BUILD_CONFIG.txt` + `SHA256SUMS.txt` alongside the release.

## 4. Runtime Discovery & Opt-In Installer Integration

- **Discovery (`backend/internal/compat/ffmpeg.go`):**
  - `compat.Open()` checks `VIBESYNC_FFMPEG_DIR` (+ `/bin`) when explicitly set, else `<exeDir>/runtime/ffmpeg` (+ `/bin`). **Never searches `PATH`**; rejects symlinks/reparse points.
  - `compat.ValidateRuntime()` launches `ffmpeg -hide_banner -version` and `ffprobe -hide_banner -version` (2s timeout, hidden window, 8 KiB cap), requires exit 0, valid version headers, `libavformat >= 60.16` (FFmpeg 6.1+), and matching `libavformat` major versions. Incompatible/broken/partial pairs fail closed with a clear stderr log (`compat: rejected FFmpeg runtime...`) and `compatEngine == nil`.
  - If an explicit `VIBESYNC_FFMPEG_DIR` is invalid/incompatible/missing, `Open()` fails closed rather than silently falling back.
- **Installer staging (`scripts/build-installer.ps1` + `scripts/windows/VibeSync.iss`):**
  - **Default production mode (no `-FFmpegRuntimeDir`):** Does **NOT** bundle FFmpeg binaries; writes clear `NOTICE.txt` noting FFmpeg is not bundled.
  - **Opt-in `-FFmpegRuntimeDir <path>`:** Validates `ffmpeg.exe` & `ffprobe.exe` (no reparse points, `-version` + `libavformat` major match & `>= 60.16`), requires a `LICENSE*`/`COPYING*` file, copies ONLY `ffmpeg.exe`, `ffprobe.exe`, `*.dll`, and license/notice/config/checksum docs into `bin\installer-stage\runtime\ffmpeg\` (excluding `ffplay.exe`, `doc/`, `include/`, `lib/`, `presets/`), generates `RUNTIME_SHA256SUMS.txt` and `ARTIFACT_INVENTORY.txt`, and passes `/DIncludeFFmpeg=1` to `ISCC.exe`.
  - If `-FFmpegRuntimeDir` lacks a minimal-build provenance marker (e.g., `BUILD_CONFIG.txt` containing `vibesync-lgpl`), `NOTICE.txt` explicitly stamps **`DEV/TEST STAGING ONLY — NOT CLEARED FOR PUBLIC REDISTRIBUTION`**.
  - Never downloads FFmpeg during install, never modifies system `PATH`, never touches global FFmpeg installations, and preserves offline operation.

## 5. Redistribution, LGPLv3 & Patent Review Checklist (Legal Review Required)

> **Disclaimer:** This document is an engineering checklist, **NOT legal advice**. Qualified legal counsel must review all items below prior to any public or commercial distribution.

1. **LGPLv3 Combined-Work Obligations** (when bundling FFmpeg DLLs):
   - Provide `COPYING.LGPLv3` (and `COPYING.GPLv3` if referenced by LGPLv3 Section 0) with every copy of the installer/portable zip.
   - Include a prominent notice that VibeSync uses FFmpeg under LGPLv3 and document the dynamic-linking design so end users can replace `avcodec-*.dll` / `avformat-*.dll` / etc. in `{app}\runtime\ffmpeg\`.
   - Provide **Complete Corresponding Source** for the exact shipped FFmpeg revision, `scripts/build-ffmpeg-lgpl.sh`, exact configure flags (`BUILD_CONFIG.txt`), and any patches — either bundled or via a valid LGPLv3 written offer / hosted release asset matching the binary checksums.
   - Do not apply technical/anti-modification restrictions preventing users from running modified LGPLv3 DLLs with VibeSync.
2. **Third-Party Library Licenses:**
   - Minimal build (`ENABLE_ZLIB=0`): audit MinGW-w64 runtime / `winpthreads` notices (if statically linked into DLLs by gcc, include GCC Runtime Library Exception & winpthreads BSD/MIT notice!).
   - Dev BtbN build: **NOT audited** (~40+ external static libs) — do **not** ship publicly.
3. **Codec Patent Review (Separate from Copyright/LGPL):**
   - **H.264 / AVC** (demuxing, `h264` decoder/parser, stream-copy remuxing) — check AVC patent pool / territory rules.
   - **AAC** (`aac` **encoder** and decoder) — check Via Licensing Alliance / AAC patent obligations.
   - **Dolby AC-3 & E-AC-3** (`ac3` / `eac3` decoders) — check Dolby patent status by territory (AC-3 patents expired in several jurisdictions; E-AC-3 requires jurisdiction-specific review!).
   - **DTS / DCA** (`dca` decoder) — check DTS/Xperi patent status by territory.
   - **MP3** (decoder — core patents expired in major jurisdictions, confirm target territories) & **Opus** (royalty-free RFC 6716; confirm).
4. **Inno Setup Compiler License Notice:**
   - The local dev machine's `ISCC.exe` (`6.7.3`) displays `Inno Setup — Non-commercial use only` — confirm commercial/distribution licensing terms before shipping a commercial release.
