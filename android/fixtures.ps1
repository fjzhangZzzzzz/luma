param([string]$FFmpeg = 'ffmpeg')
$ErrorActionPreference = 'Stop'
$assets = Join-Path $PSScriptRoot 'src/debug/assets'
New-Item -ItemType Directory -Force $assets | Out-Null
@"
1
00:00:00,100 --> 00:00:02,900
Luma A

2
00:00:03,000 --> 00:00:07,900
Luma B
"@ | Set-Content (Join-Path $assets 'probe-cues.srt') -Encoding ascii
foreach ($spec in '1920x1080 libx264 yuv420p','1920x1080 libx265 yuv420p','1920x1080 libx265 yuv420p10le','3840x2160 libx265 yuv420p10le') {
    $size, $encoder, $pixel = $spec.Split(' ')
    $file = Join-Path $assets "probe-$size-$encoder-$pixel.mp4"
    $extra = @()
    if ($encoder -eq 'libx265') { $extra = @('-tag:v','hvc1','-x265-params','pools=4:log-level=error') }
    & $FFmpeg -y -v error -f lavfi -i "testsrc2=size=${size}:rate=24" -f lavfi -i 'sine=frequency=440:sample_rate=48000' -t 8 -c:v $encoder -threads 4 -preset ultrafast -g 24 -pix_fmt $pixel -crf 27 @extra -c:a aac -af volume=0.12 -ac 2 -movflags +faststart $file
    if ($LASTEXITCODE) { throw "Encoding failed for $spec" }
}

$video = Join-Path $assets 'probe-1920x1080-libx264-yuv420p.mp4'
$dual = Join-Path $assets 'probe-dual.mkv'
& $FFmpeg -v error -y -i $video -f lavfi -i 'sine=frequency=660:sample_rate=48000' -t 8 -map 0:v -map 0:a -map 1:a -c copy -c:a:1 aac -filter:a:1 volume=0.12 -ac:a:1 2 -metadata:s:a:0 language=eng -metadata:s:a:1 language=zho -disposition:a:0 default -disposition:a:1 0 $dual
if ($LASTEXITCODE) { throw 'MKV mux failed' }
$cn = Join-Path $assets 'probe-zh.srt'
$original = Get-Content (Join-Path $assets 'probe-cues.srt') -Raw
$original.Replace('Luma A','光影甲').Replace('Luma B','光影乙') | Set-Content $cn -Encoding utf8
& $FFmpeg -v error -y -i $cn (Join-Path $assets 'probe-zh.ass')
if ($LASTEXITCODE) { throw 'ASS conversion failed' }
