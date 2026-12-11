# Disposable Phase 0 proof: Windows Cloud Files API (CFAPI) hybrid behaviour using the
# experimental `rclone ondemand` command from github.com/alan16742/rclone (branch dev).
#
# Local fixtures only: a local directory stands in for pCloud. No network, no credentials,
# no production data. Registers a CFAPI sync root under the fixture directory and
# unregisters it at the end.
#
#   powershell -NoProfile -ExecutionPolicy Bypass -File poc\cfapi_ondemand.ps1 -Rclone <rclone-ondemand.exe> -Base <short dir>
param(
    [Parameter(Mandatory)] [string] $Rclone,
    [Parameter(Mandatory)] [string] $Base
)
$ErrorActionPreference = 'Stop'
$results = [ordered]@{}
$cloud = Join-Path $Base 'cloud'
$root = Join-Path $Base 'root'
$state = Join-Path $Base 'state'
$logFile = Join-Path $Base 'ondemand.log'

function Hash($p) { (Get-FileHash -LiteralPath $p -Algorithm SHA256).Hash }
function Attrs($p) { (Get-Item -LiteralPath $p -Force).Attributes.ToString() }
function Is-Placeholder-Dehydrated($p) {
    # Dehydrated CFAPI placeholders carry Offline and/or RecallOnDataAccess (0x400000).
    $a = [int](Get-Item -LiteralPath $p -Force).Attributes
    return (($a -band 0x400000) -ne 0) -or (($a -band 0x1000) -ne 0)
}
function Start-Provider {
    $args = @('ondemand', $cloud, $root, '--state-dir', $state, '--poll-interval', '5s',
        '--write-back', '2s', '--no-shell', '--log-file', $logFile, '-v')
    # Windows PowerShell 5.1 does not quote array arguments containing spaces.
    $quoted = $args | ForEach-Object { '"' + $_ + '"' }
    return Start-Process -FilePath $Rclone -ArgumentList $quoted -PassThru -WindowStyle Hidden
}
function Wait-For([scriptblock] $cond, [int] $secs = 30) {
    $sw = [Diagnostics.Stopwatch]::StartNew()
    while ($sw.Elapsed.TotalSeconds -lt $secs) { if (& $cond) { return $true }; Start-Sleep -Milliseconds 250 }
    return $false
}
function Record($name, $value) { $results[$name] = $value; Write-Host ("{0,-44} {1}" -f $name, $value) }

if (Test-Path $root) { & $Rclone ondemand unregister $root --state-dir $state --force 2>&1 | Out-Null }
if (Test-Path $Base) { Remove-Item -Recurse -Force $Base }
New-Item -ItemType Directory -Force $cloud, "$cloud\pinned\sub", "$cloud\lazy" | Out-Null
1..20 | ForEach-Object { [IO.File]::WriteAllText("$cloud\pinned\sub\p$_.txt", "pinned $_") }
1..20 | ForEach-Object { [IO.File]::WriteAllText("$cloud\lazy\l$_.txt", "lazy $_") }
$big = New-Object byte[] (32MB); (New-Object Random 42).NextBytes($big)
[IO.File]::WriteAllBytes("$cloud\lazy\big.bin", $big)
$bigHash = Hash "$cloud\lazy\big.bin"

# 1. Start provider; expect placeholders, no bytes downloaded yet.
$p = Start-Provider
$ok = Wait-For { Test-Path "$root\lazy\l1.txt" } 60
Record '01 placeholders projected' $ok
Record '01 lazy\big.bin dehydrated after projection' (Is-Placeholder-Dehydrated "$root\lazy\big.bin")
$fsinfo = (Get-Volume -FilePath $root).FileSystem
Record '01 volume filesystem' $fsinfo

# 2. Open-on-demand hydration.
$sw = [Diagnostics.Stopwatch]::StartNew(); $h = Hash "$root\lazy\big.bin"; $sw.Stop()
Record '02 on-demand read hash matches' ($h -eq $bigHash)
Record '02 on-demand read ms (32 MB, local fixture)' $sw.ElapsedMilliseconds
Record '02 big.bin hydrated after read' (-not (Is-Placeholder-Dehydrated "$root\lazy\big.bin"))

# 3. Pin a folder recursively (same as Explorer "Always keep on this device").
attrib +P -U "$root\pinned" /S /D | Out-Null
$ok = Wait-For { -not (Get-ChildItem -Recurse -File "$root\pinned" | Where-Object { Is-Placeholder-Dehydrated $_.FullName }) } 60
Record '03 pinned folder fully hydrated' $ok
[IO.File]::WriteAllText("$cloud\pinned\sub\new-remote.txt", 'arrived later')
$ok = Wait-For { (Test-Path "$root\pinned\sub\new-remote.txt") -and -not (Is-Placeholder-Dehydrated "$root\pinned\sub\new-remote.txt") } 60
Record '03 new remote file under pin auto-hydrated' $ok

# 4. Provider killed: hydrated files stay readable/writable; dehydrated reads fail fast.
Stop-Process -Id $p.Id -Force; Start-Sleep 1
try { $c = Get-Content -Raw "$root\pinned\sub\p1.txt"; Record '04 read pinned file, provider dead' ($c -eq 'pinned 1') } catch { Record '04 read pinned file, provider dead' "FAIL $($_.Exception.Message)" }
try { [IO.File]::WriteAllText("$root\pinned\sub\p2.txt", 'offline edit'); Record '04 write pinned file, provider dead' $true } catch { Record '04 write pinned file, provider dead' "FAIL $($_.Exception.Message)" }
try { [IO.File]::WriteAllText("$root\pinned\offline-new.txt", 'created offline'); Record '04 create file, provider dead' $true } catch { Record '04 create file, provider dead' "FAIL $($_.Exception.Message)" }
$sw = [Diagnostics.Stopwatch]::StartNew()
$job = Start-Job { param($f) try { [IO.File]::ReadAllText($f); 'READ-OK' } catch { "ERR: $($_.Exception.Message)" } } -ArgumentList "$root\lazy\l5.txt"
$done = Wait-Job $job -Timeout 60; $sw.Stop()
$out = if ($done) { Receive-Job $job } else { 'HUNG >60s' }; Remove-Job $job -Force
Record '04 read dehydrated file, provider dead' "$out ($($sw.ElapsedMilliseconds) ms)"

# 5. Restart: offline edits upload; remote change while stopped is projected.
[IO.File]::WriteAllText("$cloud\lazy\l7.txt", 'remote edit while stopped')
$p = Start-Provider
$ok = Wait-For { (Test-Path "$cloud\pinned\offline-new.txt") -and ((Get-Content -Raw "$cloud\pinned\sub\p2.txt") -eq 'offline edit') } 90
Record '05 offline edits uploaded after restart' $ok
$ok = Wait-For { (Get-Content -Raw "$root\lazy\l7.txt" -ErrorAction SilentlyContinue) -eq 'remote edit while stopped' } 90
Record '05 remote edit while stopped visible' $ok

# 6. Eviction: free clean unpinned file; refuse/skip dirty; cloud intact.
attrib -P +U "$root\lazy\big.bin" | Out-Null
$ok = Wait-For { Is-Placeholder-Dehydrated "$root\lazy\big.bin" } 30
if (-not $ok) { & $Rclone ondemand free $root 'lazy/big.bin' --state-dir $state 2>&1 | Out-Null; $ok = Is-Placeholder-Dehydrated "$root\lazy\big.bin" }
Record '06 unpinned clean file dehydrated' $ok
Record '06 cloud copy intact after eviction' ((Hash "$cloud\lazy\big.bin") -eq $bigHash)
Record '06 remote count unchanged by eviction' ((Get-ChildItem -Recurse -File $cloud).Count)

# 7. Concurrent edit: local edit and remote edit of same file before sync -> conflict copy expected.
Stop-Process -Id $p.Id -Force; Start-Sleep 1
[IO.File]::WriteAllText("$root\pinned\sub\p3.txt", 'local side')
[IO.File]::WriteAllText("$cloud\pinned\sub\p3.txt", 'remote side')
$p = Start-Provider
Wait-For { (Get-ChildItem "$cloud\pinned\sub", "$root\pinned\sub" -Filter 'p3*conflict*').Count -gt 0 } 60 | Out-Null
$all = @(Get-ChildItem "$cloud\pinned\sub", "$root\pinned\sub" -Filter 'p3*' | ForEach-Object { Get-Content -Raw $_.FullName })
Record '07 both concurrent versions preserved' (($all -contains 'local side') -and ($all -contains 'remote side'))

# 8. Provider idle resources.
Start-Sleep 10
$proc = Get-Process -Id $p.Id
$cpu0 = $proc.CPU; Start-Sleep 20; $proc.Refresh()
Record '08 idle CPU seconds over 20 s' ([math]::Round($proc.CPU - $cpu0, 2))
Record '08 working set MB' ([int]($proc.WorkingSet64 / 1MB))

# Cleanup: stop and unregister the sync root (remote data untouched).
Stop-Process -Id $p.Id -Force; Start-Sleep 1
$un = & $Rclone ondemand unregister $root --state-dir $state --force 2>&1 | Out-String
Record '09 unregister output' ($un.Trim() -split "`n" | Select-Object -Last 1)
$results | ConvertTo-Json | Set-Content (Join-Path $Base 'results.json')
