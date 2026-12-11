# LIVE: forked `rclone ondemand` (CFAPI) against real pCloud, confined to
# <sandbox>/phase0-live/cfapi via the root_folder_id-scoped remote `pcs-sandbox:`.
#   powershell -NoProfile -ExecutionPolicy Bypass -File poc\live\cfapi_live.ps1 -Bin <dir> -Base <local dir>
param([Parameter(Mandatory)] [string] $Bin, [Parameter(Mandatory)] [string] $Base)
$ErrorActionPreference = 'Continue'  # native stderr must not abort (PS 5.1); checks are explicit
$Conf = Join-Path $env:LOCALAPPDATA 'PcloudSync\sandbox\rclone.conf'
$R = Join-Path $Bin 'rclone.exe'; $OD = Join-Path $Bin 'rclone-ondemand.exe'
$remote = 'pcs-sandbox:phase0-live/cfapi'
$root = "$Base\root"; $state = "$Base\state"; $log = "$Base\ondemand.log"
$results = [ordered]@{}
function Rc { $ErrorActionPreference = 'Continue'; & $R --config $Conf @args 2>&1 | ForEach-Object { "$_" } }
function RcCat($rel, $text) { $ErrorActionPreference = 'Continue'; $text | & $R --config $Conf rcat "$remote/$rel" 2>&1 | Out-Null }
function RcGet($rel) { $ErrorActionPreference = 'Continue'; (& $R --config $Conf cat "$remote/$rel" 2>$null) -join "`n" }
function Dehydrated($p) { $a = [int](Get-Item -LiteralPath $p -Force).Attributes; (($a -band 0x400000) -ne 0) -or (($a -band 0x1000) -ne 0) }
function Record($k, $v) { $results[$k] = $v; Write-Host ("{0,-50} {1}" -f $k, $v) }
function Wait-For([scriptblock] $c, [int] $s = 60) { $sw = [Diagnostics.Stopwatch]::StartNew(); while ($sw.Elapsed.TotalSeconds -lt $s) { try { if (& $c) { return [math]::Round($sw.Elapsed.TotalSeconds, 1) } } catch {}; Start-Sleep -Milliseconds 300 }; return $null }
function Start-P {
    $a = @('--config', $Conf, 'ondemand', $remote, $root, '--state-dir', $state, '--poll-interval', '30s',
        '--write-back', '3s', '--no-shell', '--log-file', $log, '-v') | ForEach-Object { '"' + $_ + '"' }
    Start-Process $OD -ArgumentList $a -PassThru -WindowStyle Hidden
}

if (Test-Path $root) { & $OD ondemand unregister $root --state-dir $state --force 2>&1 | Out-Null }
if (Test-Path $Base) { Remove-Item -Recurse -Force $Base }
New-Item -ItemType Directory -Force $Base | Out-Null
Rc purge $remote | Out-Null
$seed = "$Base\seed"; New-Item -ItemType Directory -Force "$seed\pinned\sub", "$seed\lazy" | Out-Null
foreach ($i in 1..10) { [IO.File]::WriteAllText("$seed\pinned\sub\p$i.txt", "pinned $i"); [IO.File]::WriteAllText("$seed\lazy\l$i.txt", "lazy $i") }
$big = New-Object byte[] (64MB); (New-Object Random 7).NextBytes($big); [IO.File]::WriteAllBytes("$seed\lazy\big.bin", $big)
$bigHash = (Get-FileHash "$seed\lazy\big.bin" -Algorithm SHA256).Hash
Rc copy $seed $remote | Out-Null

$p = Start-P
Record 'L01 placeholders projected (s)' (Wait-For { Test-Path "$root\lazy\big.bin" } 120)
Record 'L01 big.bin dehydrated' (Dehydrated "$root\lazy\big.bin")
$sw = [Diagnostics.Stopwatch]::StartNew(); $h = (Get-FileHash "$root\lazy\big.bin" -Algorithm SHA256).Hash; $sw.Stop()
Record 'L02 on-demand 64 MiB read hash ok' ($h -eq $bigHash)
Record 'L02 on-demand 64 MiB read (s)' ([math]::Round($sw.Elapsed.TotalSeconds, 1))
attrib +P "$root\pinned" /S /D | Out-Null
Record 'L03 pinned folder hydrated (s)' (Wait-For { -not (Get-ChildItem -Recurse -File "$root\pinned" | Where-Object { Dehydrated $_.FullName }) } 120)
RcCat 'pinned/sub/new-remote.txt' 'arrived later'
Record 'L03 new remote file under pin visible+hydrated (s)' (Wait-For { (Test-Path "$root\pinned\sub\new-remote.txt") -and -not (Dehydrated "$root\pinned\sub\new-remote.txt") } 180)
[IO.File]::WriteAllText("$root\pinned\sub\p1.txt", 'local online edit')
Record 'L04 local edit uploaded (s)' (Wait-For { (RcGet 'pinned/sub/p1.txt') -eq 'local online edit' } 120)

Stop-Process -Id $p.Id -Force; Start-Sleep 1
Record 'L05 provider dead: read pinned' ([IO.File]::ReadAllText("$root\pinned\sub\p2.txt") -eq 'pinned 2')
[IO.File]::WriteAllText("$root\pinned\sub\p2.txt", 'offline edit'); [IO.File]::WriteAllText("$root\pinned\offline-new.txt", 'created offline')
RcCat 'lazy/l3.txt' 'remote edit while stopped'
[IO.File]::WriteAllText("$root\pinned\sub\p4.txt", 'local side'); RcCat 'pinned/sub/p4.txt' 'remote side'
$p = Start-P
Record 'L06 offline edits uploaded after restart (s)' (Wait-For { ((RcGet 'pinned/sub/p2.txt') -eq 'offline edit') -and ((RcGet 'pinned/offline-new.txt') -eq 'created offline') } 180)
Record 'L06 remote edit while stopped visible (s)' (Wait-For { [IO.File]::ReadAllText("$root\lazy\l3.txt") -eq 'remote edit while stopped' } 180)
Start-Sleep 10
$names = (Rc lsf "$remote/pinned/sub") -join ','
$conf = @(Get-ChildItem "$root\pinned\sub" -Filter 'p4*' | ForEach-Object { [IO.File]::ReadAllText($_.FullName) })
Record 'L07 concurrent edit both kept locally' (($conf -contains 'local side') -and ($conf -contains 'remote side'))
Record 'L07 remote names for p4*' (($names -split ',' | Where-Object { $_ -like 'p4*' }) -join ' | ')

attrib -P +U "$root\lazy\big.bin" | Out-Null
Record 'L08 unpinned clean file dehydrated (s)' (Wait-For { Dehydrated "$root\lazy\big.bin" } 60)
Record 'L08 remote big.bin still present' ([bool](Rc lsf "$remote/lazy" | Select-String -SimpleMatch 'big.bin'))

Start-Sleep 15; $proc = Get-Process -Id $p.Id; $c0 = $proc.CPU; Start-Sleep 60; $proc.Refresh()
Record 'L09 idle CPU-s over 60 s (live ChangeNotify)' ([math]::Round($proc.CPU - $c0, 2))
Record 'L09 working set MB' ([int]($proc.WorkingSet64 / 1MB))

# Known-unsafe behaviour check against the real backend (local copies only at risk; fixture data).
$before = @(Get-ChildItem -Recurse -File "$root\pinned").Count
Rc moveto $remote 'pcs-sandbox:phase0-live/cfapi-away' | Out-Null   # engine ROOT disappears
Start-Sleep 75
$after = @(Get-ChildItem -Recurse -File "$root\pinned" -ErrorAction SilentlyContinue).Count
Record 'L10 remote ROOT missing 75 s: local pinned files before/after' "$before / $after"
Rc moveto 'pcs-sandbox:phase0-live/cfapi-away' $remote | Out-Null

Stop-Process -Id $p.Id -Force; Start-Sleep 1
& $OD ondemand unregister $root --state-dir $state --force 2>&1 | Select-Object -Last 1 | ForEach-Object { Record 'L11 unregister' $_ }
$results | ConvertTo-Json | Set-Content -Encoding utf8 "$Base\results.json"
