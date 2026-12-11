# LIVE R03: does a dirty rclone VFS cache (WinFsp mount) survive a hard kill and upload on restart?
# Confined to pcs-sandbox:phase0-live/mount.
param([Parameter(Mandatory)] [string] $Bin, [Parameter(Mandatory)] [string] $Base, [string] $Letter = 'M:')
$ErrorActionPreference = 'Continue'  # native stderr must not abort (PS 5.1); checks are explicit
$Conf = Join-Path $env:LOCALAPPDATA 'PcloudSync\sandbox\rclone.conf'
$R = Join-Path $Bin 'rclone.exe'; $remote = 'pcs-sandbox:phase0-live/mount'
function Rc { $ErrorActionPreference = 'Continue'; & $R --config $Conf @args 2>&1 | ForEach-Object { "$_" } }
function Record($k, $v) { Write-Host ("{0,-50} {1}" -f $k, $v) }
function Start-Mount($log) {
    $a = @('--config', $Conf, 'mount', $remote, $Letter, '--vfs-cache-mode', 'full', '--vfs-write-back', '30s',
        '--cache-dir', "$Base\cache", '--dir-cache-time', '30s', '--log-file', "$Base\$log", '-v') | ForEach-Object { '"' + $_ + '"' }
    $p = Start-Process $R -ArgumentList $a -PassThru -WindowStyle Hidden
    $sw = [Diagnostics.Stopwatch]::StartNew(); while (-not (Test-Path "$Letter\") -and $sw.Elapsed.TotalSeconds -lt 30) { Start-Sleep -Milliseconds 300 }
    return $p
}
if (Test-Path "$Letter\") { throw "$Letter already in use" }
if (Test-Path $Base) { Remove-Item -Recurse -Force $Base }
New-Item -ItemType Directory -Force $Base | Out-Null
Rc purge $remote | Out-Null; Rc mkdir $remote | Out-Null
$p = Start-Mount 'mount1.log'
Record 'M01 mounted' (Test-Path "$Letter\")
$data = New-Object byte[] (32MB); (New-Object Random 3).NextBytes($data)
[IO.File]::WriteAllBytes("$Letter\dirty.bin", $data)
$hash = (Get-FileHash "$Letter\dirty.bin" -Algorithm SHA256).Hash
Start-Sleep 2
Stop-Process -Id $p.Id -Force; Start-Sleep 2      # hard kill inside the 30 s write-back window
Record 'M02 remote has file right after kill (expect False)' ([bool](Rc lsf $remote | Select-String -SimpleMatch 'dirty.bin'))
Record 'M02 drive letter released after kill' (-not (Test-Path "$Letter\"))
$p = Start-Mount 'mount2.log'
$sw = [Diagnostics.Stopwatch]::StartNew(); $ok = $false
while ($sw.Elapsed.TotalSeconds -lt 180 -and -not $ok) { $ok = [bool](Rc lsf $remote | Select-String -SimpleMatch 'dirty.bin'); if (-not $ok) { Start-Sleep 3 } }
Record 'M03 dirty file uploaded after restart (s)' $(if ($ok) { [math]::Round($sw.Elapsed.TotalSeconds) } else { 'NOT UPLOADED' })
if ($ok) {
    Start-Sleep 3
    Rc copyto "$remote/dirty.bin" "$Base\check.bin" | Out-Null
    Record 'M03 uploaded content hash matches' ((Get-FileHash "$Base\check.bin" -Algorithm SHA256).Hash -eq $hash)
}
Select-String -Path "$Base\mount2.log" -Pattern 'dirty|upload|ERROR' | Select-Object -First 4 | ForEach-Object { Write-Host "   log: $($_.Line.Substring([Math]::Min(20,$_.Line.Length)))" }
Start-Sleep 10; $proc = Get-Process -Id $p.Id; $c0 = $proc.CPU; Start-Sleep 30; $proc.Refresh()
Record 'M04 idle mount CPU-s over 30 s / WS MB' ("{0:N2} / {1}" -f ($proc.CPU - $c0), [int]($proc.WorkingSet64 / 1MB))
Stop-Process -Id $p.Id -Force
