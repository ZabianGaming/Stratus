# Disposable repro: do edits made while the `rclone ondemand` provider is stopped survive restart?
# Local fixtures only. Leaves the sync root registered for inspection; run
#   <rclone-ondemand.exe> ondemand unregister <Base>\root --state-dir <Base>\state --force
# afterwards.
param([Parameter(Mandatory)] [string] $Rclone, [Parameter(Mandatory)] [string] $Base)
$ErrorActionPreference = 'Stop'
$cloud = "$Base\cloud"; $root = "$Base\root"; $state = "$Base\state"
New-Item -ItemType Directory -Force "$cloud\d" | Out-Null
foreach ($i in 1..5) { [IO.File]::WriteAllText("$cloud\d\f$i.txt", "orig $i") }
function Start-P($log) {
    $a = @('ondemand', $cloud, $root, '--state-dir', $state, '--poll-interval', '5s', '--write-back', '2s',
        '--no-shell', '--log-file', "$Base\$log", '-vv') | ForEach-Object { '"' + $_ + '"' }
    Start-Process $Rclone -ArgumentList $a -PassThru -WindowStyle Hidden
}
function Show($label) {
    $l = Get-ChildItem "$root\d" -File | ForEach-Object { "$($_.Name)=" + [IO.File]::ReadAllText($_.FullName) }
    $c = Get-ChildItem "$cloud\d" -File | ForEach-Object { "$($_.Name)=" + [IO.File]::ReadAllText($_.FullName) }
    Write-Host "[$label] local: $($l -join ', ')"
    Write-Host "[$label] cloud: $($c -join ', ')"
}
$p = Start-P 'run1.log'; Start-Sleep 5
attrib +P "$root\d" /S /D | Out-Null; Start-Sleep 4
Show 'after pin'
[IO.File]::WriteAllText("$root\d\f1.txt", 'online edit'); Start-Sleep 10
Show 'after online edit f1'
Stop-Process -Id $p.Id -Force; Start-Sleep 1
[IO.File]::WriteAllText("$root\d\f2.txt", 'offline edit')
[IO.File]::WriteAllText("$root\d\new.txt", 'offline new')
Show 'provider stopped, offline edits made'
$p = Start-P 'run2.log'; Start-Sleep 15
Show 'after restart'
Stop-Process -Id $p.Id -Force; Start-Sleep 1
[IO.File]::WriteAllText("$root\d\f3.txt", 'local side')
[IO.File]::WriteAllText("$cloud\d\f3.txt", 'remote side')
$p = Start-P 'run3.log'; Start-Sleep 15
Show 'after concurrent edit + restart'
Stop-Process -Id $p.Id -Force
