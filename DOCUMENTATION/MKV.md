# Direct MKV playback

The native picker accepts MKV alongside MP4, M4V and WebM. The host reads the EBML document type and track CodecIDs, including the legacy VFW FourCC where present. This is metadata inspection, not a bitstream validator. The reader skips payloads by offset, limits metadata to 4,096 elements and 64 tracks, and rejects malformed sizes, unsupported unknown lengths or missing video metadata. Inspection happens before replacing the current movie. There is no converter, temporary movie copy, codec download or network lookup.

Each admitted device receives the original bytes through the existing authenticated Range endpoint. Clients show the declared codec families and let the local media engine attempt decoding. An unsupported client cannot change what the other clients receive. Chromium's decoded audio counter or an available audio track list can help detect missing sound. Engines exposing neither may silently omit audio. Subtitle selection is limited to text tracks exposed by the browser. No subtitle extraction, alternate audio switching or burn-in is included.

## Reproducing the tests

The fixtures stay in the ignored `.tools` directory. Neither the app nor ordinary tests fetch files. Test material is available separately from these sources.

- [LoremFile MKV samples](https://loremfile.dev/mkv/) — [VP9/Opus](https://loremfile.dev/mkv/vp9-opus-720p-5s.mkv) and [H.264/AAC](https://loremfile.dev/mkv/720p-5s.mkv). Save under the original filenames.
- [IETF CELLAR Matroska suite](https://github.com/ietf-wg-cellar/matroska-test-files/tree/e6965e5ca666322ed93e2748a10a4f132309e005/test_files) — test1.mkv (Big Buck Bunny) and test5.mkv (Elephants Dream), Blender Foundation, CC BY. Test 1 declares the MP42 FourCC. Test 5 has two AAC tracks and eight UTF-8 subtitle entries.
- The existing local movie.mp4 control from the original streaming tests.

Run in PowerShell from the project root with the local toolchain. The optional UI probe uses Windows UI Automation and native file dialog controls, Playwright, Chrome and Chromium. Set PLAYWRIGHT_MODULE to the installed Playwright package path if necessary and VIBESYNC_BROWSER to the Chromium executable. No test tools are required by guests.

```powershell
$env:VIBESYNC_FIXTURES = (Resolve-Path .tools).Path
& .\.tools\go\bin\go.exe -C backend test ./internal/room ./internal/server -count=1 -run 'Test(MKV|Movie|LargeSparseMovie|Playback)'
node --test frontend/src/movie.test.mjs frontend/src/Sync.test.mjs frontend/src/gestures.test.mjs
.\scripts\build.ps1 -TestDesktop
node scripts/mkv-test.cjs
```

## Phase 1 results

The native WebView2 host (159.0.4402.78), Chromium headless shell (159.0.8154.6) and Chrome (159.0.8154.113) ran together on one Windows PC. Each test went through the Windows picker and the real room. The probe counted presented frames with requestVideoFrameCallback and measured nonzero decoded audio via a Web Audio analyser, with test output silenced. The table shows the results after synchronized seek and resume, in host, Chromium and Chrome order.

| Fixture | Seek on all three | Presented frames | Peak sample amplitudes |
|---|---|---|---|
| VP9 / Opus MKV | 2.9 s | 32 / 32 / 30 | .12552 / .11924 / .12552 |
| H.264 / AAC MKV | 2.9 s | 30 / 32 / 30 | .12523 / .11897 / .12523 |
| test5.mkv | 19 s | 26 / 26 / 25 | .72691 / .69057 / .72691 |
| test1.mkv | Video unavailable | No video dimensions, all clients reported MP42 | Audio alone not tested |
| MP4 control | 11.5 s | 19 / 19 / 19 | .02019 / .01918 / .02019 |

Chromium used 95% movie volume while the other two clients stayed at 100%. The largest sampled post-resume pause position spread was 9 ms. These are short, same-machine samples, not a continuous drift measurement. None of the engines exposed the eight text tracks in test5.mkv, so the subtitle menu and rendering could not be exercised. Physical speakers, other devices, other browser families, offline isolation, HTTPS, resource benchmarks and long movies were not tested in the UI. The large sparse file test verifies backend offsets only.

## Remux feasibility, design only

[ebml-go / mkvcore](https://pkg.go.dev/github.com/at-wat/ebml-go/mkvcore) (Apache-2.0) provides stream-oriented block readers. Its [WebM writer](https://pkg.go.dev/github.com/at-wat/ebml-go/webm) is a candidate for VP9/Opus. [mp4ff](https://github.com/Eyevinn/mp4ff) (MIT) supports fragmented MP4 construction for H.264/AAC. Both have published releases. Review exact versions, licenses, notices and transitive dependencies before adoption. Neither library alone establishes end-to-end MKV conversion or browser compatibility.

- Keep compressed samples unchanged. Copying, parsing and packaging still consume CPU and I/O. Bound queues and cache bytes across viewers, cancel on disconnect and avoid a full-file conversion. A two-second payload at 20 Mbit/s is about 5 MB before overhead. That is a sizing example, not a benchmark.
- Translate Matroska timestamp scales, cluster-relative offsets, lacing and codec delay. Verify decode versus presentation order for B-frames, keyframes, non-zero starts, track alignment and seek drift. Missing timing information can make a safe remux impractical.
- Prefer indexed, keyframe-aligned fragments with initialization metadata and a bounded shared cache. Matroska Cues refer to input offsets. A linear output pipe cannot implement arbitrary HTTP byte ranges. Use a separate authorized segment path with tested browser support or generate a stable output byte index. Keep the original Range path available.
- Select an already decodable audio track. Remuxing cannot supply missing video or audio decoders. UTF-8 text could be exposed separately as WebVTT after testing timing and escaping. Styled ASS and image-based subtitles require separate rendering decisions.
- First demonstrate a device that decodes the same elementary streams in MP4 or WebM but fails on MKV. Only that case justifies a container-only prototype. No remux code or dependencies were added.
