# VibeSync FFmpeg Runtime Packaging & Redistribution Specification

> **Status:** **MINIMAL LGPLv3 RUNTIME BUILT, VERIFIED & DEV-PACKAGED — PUBLIC REDISTRIBUTION STILL BLOCKED BY LEGAL, SOURCE-OFFER, PATENT, CLEAN-VM & SIGNING REVIEWS**
>
> **Important:** Software license flags (`--disable-gpl --disable-nonfree --enable-version3`) are **NOT** proof of complete legal or codec-patent compliance. The old developer `.tools/ffmpeg/` bundle (`179.44 MB` BtbN snapshot with ~40+ excess third-party libraries) remains **NOT approved for public redistribution**.

## 1. Exact Runtime Requirements (Audited Against Source & Reconciled With FFmpeg 8.1.4 Build)

Audited directly against `backend/internal/compat/ffmpeg.go`, `backend/internal/compat/audio.go`, and `backend/internal/compat/subtitles.go` and verified by compiling and running the real binaries:

| Category | Required by VibeSync | Built in `8.1.4-vibesync-lgpl` | Notes |
|---|---|---|---|
| **Executables** | `ffmpeg.exe`, `ffprobe.exe` | **YES** (`464,896` B, `206,336` B) | `ffplay.exe` excluded (`CONFIG_FFPLAY 0`) |
| **FFmpeg DLLs** | `avcodec`, `avformat`, `avfilter`, `avutil`, `swresample` | **YES** (+ `swscale-9.dll`) | Dynamically linked for LGPLv3 replaceability; `avdevice` disabled (`CONFIG_AVDEVICE 0`) |
| **Compiler runtime DLL** | None assumed | `libwinpthread-1.dll` (`71,774` B) | Imported by `avutil-60.dll` via POSIX-threaded GCC `libgcc`; MIT license bundled (`COPYING.winpthreads.txt`) |
| **OS / CRT dependencies** | Windows 10/11 system/UCRT | `KERNEL32`, `SHELL32`, `bcrypt`, `api-ms-win-crt-*`, `api-ms-win-core-synch-*` | Zero non-OS external DLLs beyond bundled FFmpeg + `libwinpthread-1.dll` |
| **Demuxers** | `matroska`, `mov`, `srt`, `ass`, `webvtt` | **YES** | `hls` demuxer intentionally omitted (VibeSync probes source files and emitted fMP4 via `mov`, never `.m3u8`) |
| **Decoders** | `h264`, `eac3`, `ac3`, `dca`, `aac`, `mp3`, `mp3float`, `opus`, `subrip`, `srt`, `ass`, `ssa`, `webvtt`, `movtext` (`mov_text`), `text` | **YES** (all 15!) | Configure symbol for MP4 `mov_text` is **`movtext`** (caught during Phase 3A verification!) |
| **Encoders** | `aac`, `webvtt` | **YES** | Stereo 48 kHz 192 kbps AAC-LC; WebVTT subtitle extraction to `pipe:1` |
| **Muxers** | `hls`, `mp4`, `webvtt`, `framemd5` | **YES** (+ auto-enabled `adts,latm,mov,mpegts`) | `matroska` muxer intentionally omitted; `audio_test.go` accepts `VIBESYNC_FIXTURE_FFMPEG` strictly for fixture authoring |
| **Protocols** | `file`, `pipe` | **YES** | `CONFIG_NETWORK 0` — zero network protocols compiled in |
| **Parsers** | `h264`, `aac`, `ac3`, `dca`, `opus`, `mpegaudio` | **YES** | |
| **Bitstream filters** | `aac_adtstoasc`, `extract_extradata` | **YES** (+ auto-enabled `h264/hevc/vvc_mp4toannexb`, `vp9_superframe`) | |
| **Audio filters** | `aresample`, `aformat`, `anull` | **YES** (+ auto-enabled `atrim,crop,format,hflip,null,rotate,transpose,trim,vflip`) | |
| **External codec / HW libs** | None | **NONE** (`External libraries:` empty) | Zero `libopenh264`, `libx264`, `libass`, `libmp3lame`, `libopus`, CUDA, Vulkan, QSV, AMF, SDL2 |
| **Version floor** | FFmpeg `>= 6.1` (`libavformat >= 60.16`) | `8.1.4-vibesync-lgpl` (`libavformat 62.12`) | Enforced by `compat.ValidateRuntime()` |

> **Optional `zlib` note:** Built with `ENABLE_ZLIB=0` (`CONFIG_ZLIB 0`). All verified repo fixtures passed without zlib. If real user MKVs with zlib-compressed headers/tracks are encountered later, test `ENABLE_ZLIB=1` and bundle zlib's permissive license and source provenance.

## 2. Newly Built Minimal LGPLv3 Runtime (Provenance, Config & Hashes)

- **Upstream source:** Official FFmpeg **`8.1.4`** (tag `n8.1.4`, released Nov 30, 2026) — `https://ffmpeg.org/releases/ffmpeg-8.1.4.tar.xz` (`11,782,376` B)
- **Verified source SHA-256:** `8155bdaf6640bfcec206d543a152832d1737a225eb64edf7d9e4f912f0f04bac`
- **PGP signature check (`gpg --batch --verify`):** `Good signature from "FFmpeg release signing key <ffmpeg-devel@ffmpeg.org>"` (RSA key `FCF9 86EA 15E6 E293 A564 4F10 B432 2F04 D676 58D8`, timestamp `Mon, Nov 30, 2026 11:18:20 PM IST`, fetched from `https://ffmpeg.org/ffmpeg-devel.asc`; User ID trust level `[unknown]` as expected without local web-of-trust signing).
- **Isolated reproducible build env (no permanent Windows install):**
  - Pinned official MSYS2 base archive: `msys2-base-x86_64-20261216.tar.xz` (`43,212,840` B, verified `SHA256: 4fc0648206189b7a97146dcd52ab305e26f64475910d7933f2e905d3d5c2b702`), extracted strictly in scratch storage and mounted on a temporary space-free `subst` drive.
  - Toolchain (`TOOLCHAIN_MANIFEST.txt`): `gcc 16.2.0` (`mingw-w64-ucrt-x86_64-gcc 16.2.0-9`), `nasm 3.02-1`, `make 4.4.1-3`, `pkgconf 3.0.12-1`, `diffutils 3.12-1`, `binutils 2.47-6`, `headers/crt/winpthreads 14.0.0.r861.g1ab7bf398-1`.
  - Build script: `scripts/build-ffmpeg-lgpl.sh` (`FFMPEG_BUILD_RC=0`, `9m01s`, UTC timestamp `2027-01-02T13:05:54Z`).
- **`config.h` verified flags:** `CONFIG_GPL 0`, `CONFIG_NONFREE 0`, `CONFIG_VERSION3 1`, `CONFIG_NETWORK 0`, `CONFIG_ZLIB 0`, `CONFIG_AVDEVICE 0`, `CONFIG_FFPLAY 0`, `CONFIG_SWSCALE 1`.
- **Total size:** **`8,388,196` bytes (`8.00 MiB`)** across 16 files (**`95.3%` smaller** than `.tools/ffmpeg/bin/` at `179.44 MB`!).

| File | Size (Bytes) | SHA-256 |
|---|---:|---|
| `avcodec-62.dll` | 3,165,184 | `82473be43d5377fc9420d181fb7d519e623afe606ae7c69682fc16d8e93f69eb` |
| `avfilter-11.dll` | 211,456 | `6837ea0bf4b78ecb89ede63b8bf7d31c3cf6f306ca4bd5da452e2ef498e263f9` |
| `avformat-62.dll` | 970,752 | `8697f4d3a9d070d28347c5f6789fb5539ba012d0a8252e54a11235afaac54f79` |
| `avutil-60.dll` | 1,042,944 | `46f599faf1c8607e03e4dae90f04b37ad168b232faf9d9dda1f6d0cdf424be33` |
| `swresample-6.dll` | 174,592 | `0128df3119f383546de16277ad2d2a32da98248742ad039c36d064b3b51fbfa0` |
| `swscale-9.dll` | 2,030,080 | `6df4ddcc96bef47170b7f09d36d6c4b1a2d10bb3f76f8a97ec87e64dc64f5630` |
| `libwinpthread-1.dll` | 71,774 | `80e0c11fc1faad0f179a8aa42fc60a59f67334e132e52b20cdf9dc04f7345ce6` |
| `ffmpeg.exe` | 464,896 | `ff2374d1a466c3ef02076500b4cf5f3f60d2c8a787426721d859d73dd961882b` |
| `ffprobe.exe` | 206,336 | `ba88999492f6625553033c69aeba20407dcb41d6530ddb0354b6009bc979a095` |
| `BUILD_CONFIG.txt` | 1,560 | `4d926c15512cd0fd0d7dcbd35848d5cd9dd86cb38b038af71eb15526fe7b2ca2` |
| `TOOLCHAIN_MANIFEST.txt` | 620 | `3ed746473ec236f64fd4ca7f2eb7300ce98fd77d6c8281abbd209b33dae9dafd` |
| `COPYING.LGPLv3` | 7,651 | `da7eabb7bafdf7d3ae5e9f223aa5bdc1eece45ac569dc21b3b037520b4464768` |
| `COPYING.GPLv3` *(LGPLv3 §0 ref)* | 35,147 | `8ceb4b9ee5adedde47b31e975c1d90c73ad27b6b165a1dcd80c7c545eb65b903` |
| `COPYING.winpthreads.txt` *(MIT)* | 2,883 | `63263614cdd29f2f93cba85e992f041b31f9fc7b4033692f31269489a8a1b177` |
| `NOTICE.txt` | 1,092 | `f6d516fc1525a1bc5bfcbc7f16bc53907a365c35a27197c173e1a32b93d639d8` |
| `SHA256SUMS.txt` | 1,229 | `305ed5b63cb4ae0ee97208376c76669ffd0e8229c06ca1ab583d58450efce168` |

## 3. Verification Results (Run Against the NEW Minimal `8.1.4-vibesync-lgpl` Runtime)

- `tests/e2e/verify_minimal_ffmpeg.cjs` (`12/12` PASS, Windows-only `PATH`): version/LGPLv3 flags, all required decoders (incl. `movtext`, `mp3`, `opus`), encoders, muxers, demuxers, protocols (zero network), BSFs, filters; PE import audit across all 9 binaries/DLLs; E-AC-3 MKV (`20 segs`), AC-3 MKV (`20 segs`), DTS MKV (`20 segs`), E-AC-3 MP4 (`39 segs`); `tri_mixed.mkv` shared video + 3 audio renditions; AAC normalization (`22.05 kHz mono → 48 kHz stereo`) + native Opus→AAC; `framemd5` long-GOP & 65m seek to `35:00`; embedded SRT/ASS/interleaved stream `9` & external SRT/VTT; missing/corrupt/network inputs rejected.
- `tests/e2e/verify_clean_runtime.cjs --runtime-dir <out-minimal>` (`11/11` PASS, **simulated clean-env outside repo, NOT a real clean Windows VM**): `-trimpath` clean, helper `-version=0.1.0`, updater `exit=2`, E-AC-3 (`w=640, rs=4`), `tri_mixed.mkv` (`English, Hindi, Japanese`), `eac3-long-sub.mkv` HTTP `200 WEBVTT`, clean shutdown, missing runtime warning + `/api/health 200`, incompatible FFmpeg `5.0` rejection, zero stray procs, zero `ffplay.exe` / `.tools/ffmpeg` dep.
- `verify_multilingual_audio.cjs` (`MULTILANG_E2E_ALL_PASS`, rerun clean after 1 headless WebView2 `page.screenshot()` timeout): real decoded audio verified (`445/879 Hz`, `445/738/1043 Hz`, `maxSkewSec: 0.05`, `[445, 656, 996] Hz`, `maxFFmpeg: 1`, `afterCacheBytes: 0`).
- Go `-race` (all 8 packages PASS with `VIBESYNC_FFMPEG_DIR=<out-minimal>`; `internal/compat` used `VIBESYNC_FIXTURE_FFMPEG=.tools/ffmpeg/bin/ffmpeg.exe` solely to author synthetic `bframe_promo.mkv` while all VibeSync calls ran on `out-minimal`).
- All 15 existing E2E regression suites PASS on `out-minimal` (14/15 first run; `verify_mic_gain.cjs` exited `-1073740791` after 7/8 checks on run 1 and passed `8/8` clean on rerun).

## 4. Unsigned Development Installer Comparison (Scratch Storage Only)

| Installer Variant | Size (Bytes) | Size (MiB) | Compressed Delta vs Unbundled | SHA-256 | Public Release Status |
|---|---:|---:|---:|---|---|
| Unbundled default (no `-FFmpegRuntimeDir`) | 22,826,528 | 21.77 | — | `f237673bfbb730597b5679fc97cf9a9f4f024527166e5d9f19a8a833790f273f` | Unsigned dev; requires external FFmpeg |
| Old BtbN dev bundle (`-FFmpegRuntimeDir .tools\ffmpeg`) | 74,510,310 | 71.06 | `+51,683,782` B (`+49.29 MiB`) | `b2cfb75848bec4963f426b629060994511d0512512c5fef513cbbd83440e8bef` | **DO NOT REDISTRIBUTE** |
| **New minimal LGPLv3 (`-FFmpegRuntimeDir out-minimal`)** | **25,394,982** | **24.22** | **`+2,568,454` B (`+2.45 MiB`)** | `19b52e093c3ee4cc736d3db5e626a57a441d0042b82918e92c4eaf95d941951b` | **Unsigned dev — `65.9%` smaller (`-49,115,328` B) than old dev bundle; legal/patent/VM/signing pending** |

Staged `runtime\ffmpeg\` holds 17 files (validated by `scripts/build-installer.ps1` with a Windows-only `PATH` relaunch check; zero `ffplay.exe`, `doc/`, `include/`, `lib/`, `presets/`).

## 5. Legacy Developer Runtime (`.tools/ffmpeg` — Retained for Fixture Authoring Only)

- Version `n8.1.4-43-gfc652537fd-20261223`, `179.44 MB` in `bin/`, ~40+ excess third-party/hardware libs, **NOT cleared for public redistribution**. Used in Phase 4 **only** via `VIBESYNC_FIXTURE_FFMPEG` to author synthetic `bframe_promo.mkv` inside `audio_test.go`.

## 6. Supply-Chain, LGPLv3 & Patent Review Checklist (Legal Review Required — Not Legal Advice)

1. **LGPLv3 obligations:** Ship `COPYING.LGPLv3` + `COPYING.GPLv3` (LGPLv3 §0 ref) + `NOTICE.txt` + replaceable shared DLL documentation + **complete corresponding source** (`ffmpeg-8.1.4.tar.xz` `SHA256: 8155bdaf...04bac` + `scripts/build-ffmpeg-lgpl.sh` + `BUILD_CONFIG.txt`) or compliant written offer matching shipped binary hashes.
2. **Compiler / runtime deps:** `libwinpthread-1.dll` (`71,774` B, MIT — `COPYING.winpthreads.txt` bundled; verify `mingw-w64` source availability if shipping); `libgcc` statically linked under **GCC Runtime Library Exception 3.1**.
3. **Codec patents (separate from LGPLv3):** H.264/AVC (demux/copy), AAC (encoder + decoder), Dolby AC-3 / E-AC-3, DTS/DCA, MP3, Opus (RFC 6716) — jurisdiction-specific legal review required before public/commercial distribution.
4. **Inno Setup compiler license:** Local `ISCC.exe 6.7.3` displays `Non-commercial use only` — confirm commercial licensing before commercial distribution.
5. **Reproducible CI build workflow (future):** Local build ran in isolated scratch MSYS2 (zero permanent Windows install); adding a manual-only `workflow_dispatch` GitHub Actions job when ready can re-produce binaries off-laptop with archived source + checksums.

## 7. Granular FFmpeg Release-Blocker Status

| Gate | Status | Notes |
|---|---|---|
| Build script written | **DONE** | `scripts/build-ffmpeg-lgpl.sh` (`FFMPEG_BUILD_RC=0`, fail-fast `config.h`/`config_components.h` assertions) |
| Build actually compiled | **DONE** | Upstream `ffmpeg-8.1.4.tar.xz` (SHA-256 + GPG verified), `8.39 MB`, `0` external codec libs |
| Binary runtime validated | **DONE** | `compat.ValidateRuntime()`, PE imports across 9 binaries/DLLs, Windows-only `PATH` |
| Compatibility fixtures passed | **DONE** | `12/12` direct + `11/11` clean-env sim + `MULTILANG_E2E_ALL_PASS` + 8/8 Go `-race` + 15/15 E2E |
| Installer packaged (unsigned dev) | **DONE** | `25,394,982` B (`-65.9%` vs `74.5 MB` old dev bundle), `21` files staged |
| Clean Windows 10/11 VM tested | **PENDING** | Simulated clean-env only; real VM install/upgrade/uninstall required |
| Legal / source-obligation review completed | **OPEN (Blocking)** | Corresponding-source hosting/offer, `mingw-w64`/GCC notice & Inno Setup license review |
| Codec patent review completed | **OPEN (Blocking)** | H.264, AAC, E-AC-3, AC-3, DTS, MP3 territory review required |
