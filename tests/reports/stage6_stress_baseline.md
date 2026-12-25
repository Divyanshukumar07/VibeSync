# Stage 6 High-Bitrate Stress Baseline (Pre-Fix)

- **Commit:** `c3bcbb7` (`codex/mkv-phase-1`)
- **Hardware:** `AMD Ryzen 5 5500U` (6C/12T), `15.34 GB` RAM (`4.09 GB` free), `70.78 GB` free on `C:`
- **FFmpeg:** `n8.1.4-43-gfc652537fd-20261223` (LGPL; `libopenh264` + `h264_mf -rate_control cbr` + `eac3`)

## Real-Media Pre-Fix Baseline (`TestStressRealMediaCacheLimits`)

| Fixture | Measured Mbps | Limit | Run | Peak Ledger | Peak Disk | Over Cap | Turnovers | Worker Starts / Batches | Stalls | After Close |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `p1_8m.mkv` | 8.31 | 256 MiB | 50 s | 59.68 MiB | 59.68 MiB | 0 | 20 | 1 / 0 | 0 | 0.0000 MB |
| `p2_22m.mkv` | 22.40 | 256 MiB | 60 s | 191.05 MiB | 191.06 MiB | 0 | 19 | 2 / 1 | 0 | 0.0000 MB |
| `p2_22m.mkv` | 22.40 | 512 MiB | 60 s | 202.29 MiB | 202.29 MiB | 0 | 19 | 1 / 0 | 0 | 0.0000 MB |
| `p2_22m.mkv` | 22.40 | 1024 MiB | 60 s | 202.29 MiB | 202.29 MiB | 0 | 19 | 1 / 0 | 0 | 0.0000 MB |
| `p3_45m.mkv` | 45.78 | **256 MiB** | 70 s | 254.92 MiB | **265.76 MiB** | **+9.76 MiB** | 13 | **67 / 33** | 0 | 0.0000 MB |
| `p3_45m.mkv` | 45.78 | 512 MiB | 70 s | 323.80 MiB | 323.58 MiB | 0 | 30 | 2 / 1 | 0 | 0.0000 MB |
| `p3_45m.mkv` | 45.78 | 1024 MiB | 70 s | 345.38 MiB | 345.38 MiB | 0 | 30 | 1 / 0 | 0 | 0.0000 MB |
| `p4_75m.mkv` | 70.38 | **256 MiB** | 55 s | 214.77 MiB | **255.82 MiB** | 0 *(41 MiB gap)* | 23 | **59 / 59** | 0 | 0.0000 MB |
| `p4_75m.mkv` | 70.38 | 512 MiB | 55 s | 409.99 MiB | 410.01 MiB | 0 | 23 | 5 / 4 | 0 | 0.0000 MB |
| `p4_75m.mkv` | 70.38 | 1024 MiB | 55 s | 444.11 MiB | 444.12 MiB | 0 | 20 | 1 / 0 | 0 | 0.0000 MB |
| `p3_45m_longgop.mkv` | 46.11 | 512 MiB | 38 s | 218.97 MiB | 218.98 MiB | 0 | 4 | 1 / 0 | 0 | 0.0000 MB |

## Browser Pre-Fix Baseline (`p4_75m.mkv`, 70.38 Mbps)
- `256 MiB` (Host + G1): **Host 8 stalls (3.72 s), Chrome G1 14 stalls (2.30 s)**
- `512 MiB` (Host + G1): **0 stalls**, `362.39 MiB` peak, `0 ms` clock spread
- `1024 MiB` (Host + G1): **0 stalls**, `444.11 MiB` peak, `0 ms` clock spread
