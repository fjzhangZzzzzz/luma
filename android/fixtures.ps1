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
