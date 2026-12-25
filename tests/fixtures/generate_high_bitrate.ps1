param(
    [string]$OutDir = "",
    [string]$FFmpegDir = ""
)
$ErrorActionPreference = 'Stop'
$Root = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
if (-not $OutDir) { $OutDir = Join-Path $Root '.tools\stress' }
if (-not $FFmpegDir) { $FFmpegDir = Join-Path $Root '.tools\ffmpeg' }
$ff = Join-Path $FFmpegDir 'bin\ffmpeg.exe'
$fp = Join-Path $FFmpegDir 'bin\ffprobe.exe'
if (!(Test-Path $ff)) { $ff = Join-Path $FFmpegDir 'ffmpeg.exe' }
if (!(Test-Path $fp)) { $fp = Join-Path $FFmpegDir 'ffprobe.exe' }
if (!(Test-Path $ff) -or !(Test-Path $fp)) { throw "FFmpeg/FFprobe not found under $FFmpegDir" }

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

function Make-Fixture($name, $argsList) {
    $dest = Join-Path $OutDir $name
    Write-Host "Generating $name..."
    & $ff -y -hide_banner -loglevel error @argsList $dest
    if ($LASTEXITCODE -ne 0) { throw "Failed to generate $name (exit $LASTEXITCODE)" }
}

# Profile A: ~8 Mbps, 90s, 1080p 24fps, 2s GOP, H.264 (libopenh264) + E-AC-3 5.1
Make-Fixture 'p1_8m.mkv' @(
    '-f','lavfi','-i','testsrc2=size=1920x1080:rate=24:duration=90',
    '-f','lavfi','-i','sine=frequency=440:sample_rate=48000:duration=90',
    '-vf','noise=alls=18:allf=t+u','-af','pan=5.1|c0=c0|c1=c0|c2=c0|c3=c0|c4=c0|c5=c0',
    '-c:v','libopenh264','-b:v','8M','-maxrate','10M','-bufsize','16M','-g','48','-pix_fmt','yuv420p',
    '-c:a','eac3','-b:a','384k','-f','matroska'
)

# Profile B: ~22 Mbps, 90s, 1080p 24fps, 2s GOP, H.264 (libopenh264) + E-AC-3 5.1
Make-Fixture 'p2_22m.mkv' @(
    '-f','lavfi','-i','testsrc2=size=1920x1080:rate=24:duration=90',
    '-f','lavfi','-i','sine=frequency=523:sample_rate=48000:duration=90',
    '-vf','noise=alls=32:allf=t+u','-af','pan=5.1|c0=c0|c1=c0|c2=c0|c3=c0|c4=c0|c5=c0',
    '-c:v','libopenh264','-b:v','22M','-maxrate','28M','-bufsize','44M','-g','48','-pix_fmt','yuv420p',
    '-c:a','eac3','-b:a','384k','-f','matroska'
)

# Profile C: ~45 Mbps, 90s, 1080p 30fps, 2s GOP, H.264 (h264_mf CBR) + E-AC-3 5.1
Make-Fixture 'p3_45m.mkv' @(
    '-f','lavfi','-i','testsrc2=size=1920x1080:rate=30:duration=90',
    '-f','lavfi','-i','sine=frequency=660:sample_rate=48000:duration=90',
    '-vf','noise=alls=45:allf=t+u','-af','pan=5.1|c0=c0|c1=c0|c2=c0|c3=c0|c4=c0|c5=c0',
    '-c:v','h264_mf','-rate_control','cbr','-b:v','45M','-g','60','-pix_fmt','nv12',
    '-c:a','eac3','-b:a','384k','-f','matroska'
)

# Profile D: ~70 Mbps, 60s, 1080p 30fps, 2s GOP, H.264 (h264_mf CBR) + E-AC-3 5.1
Make-Fixture 'p4_75m.mkv' @(
    '-f','lavfi','-i','testsrc2=size=1920x1080:rate=30:duration=60',
    '-f','lavfi','-i','sine=frequency=784:sample_rate=48000:duration=60',
    '-vf','noise=alls=55:allf=t+u','-af','pan=5.1|c0=c0|c1=c0|c2=c0|c3=c0|c4=c0|c5=c0',
    '-c:v','h264_mf','-rate_control','cbr','-b:v','75M','-g','60','-pix_fmt','nv12',
    '-c:a','eac3','-b:a','384k','-f','matroska'
)

# Direct MP4 control: ~20 Mbps, 30s, H.264 + AAC 2ch
Make-Fixture 'p2_20m_direct.mp4' @(
    '-f','lavfi','-i','testsrc2=size=1920x1080:rate=24:duration=30',
    '-f','lavfi','-i','sine=frequency=440:sample_rate=48000:duration=30',
    '-vf','noise=alls=30:allf=t+u',
    '-c:v','libopenh264','-b:v','20M','-g','48','-pix_fmt','yuv420p',
    '-c:a','aac','-b:a','192k','-ac','2','-movflags','+faststart'
)

# Long-GOP probe: ~46 Mbps, 40s, 6s GOP (180 frames), H.264 + E-AC-3 5.1
Make-Fixture 'p3_45m_longgop.mkv' @(
    '-f','lavfi','-i','testsrc2=size=1920x1080:rate=30:duration=40',
    '-f','lavfi','-i','sine=frequency=587:sample_rate=48000:duration=40',
    '-vf','noise=alls=45:allf=t+u','-af','pan=5.1|c0=c0|c1=c0|c2=c0|c3=c0|c4=c0|c5=c0',
    '-c:v','h264_mf','-rate_control','cbr','-b:v','45M','-g','180','-pix_fmt','nv12',
    '-c:a','eac3','-b:a','384k','-f','matroska'
)

Write-Host "=== FFPROBE MEASUREMENTS ==="
Get-ChildItem (Join-Path $OutDir '*') | Sort-Object Name | ForEach-Object {
    Write-Host "--- $($_.Name) ($([math]::Round($_.Length/1MB,2)) MB) ---"
    & $fp -v error -show_entries format=duration,bit_rate,size:stream=codec_type,codec_name,width,height,r_frame_rate,channels -of default=nw=1 $_.FullName
}
