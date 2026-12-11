# Disposable proof: deletion safety of experimental `rclone ondemand` (alan16742 fork).
# 1) Remote root disappears while running (simulates empty/failed remote listing).
# 2) Mass local deletion (ransomware-like): is it propagated without a guard?
# Local fixtures only.
param([Parameter(Mandatory)] [string] $Rclone, [Parameter(Mandatory)] [string] $Base)
$ErrorActionPreference = 'Continue'
$cloud = "$Base\cloud"; $root = "$Base\root"; $state = "$Base\state"
New-Item -ItemType Directory -Force "$cloud\docs" | Out-Null
foreach ($i in 1..50) { [IO.File]::WriteAllText("$cloud\docs\f$i.txt", "file $i") }
function Start-P($log) {
    $a = @('ondemand', $cloud, $root, '--state-dir', $state, '--poll-interval', '3s', '--write-back', '2s',
        '--no-shell', '--log-file', "$Base\$log", '-v') | ForEach-Object { '"' + $_ + '"' }
    Start-Process $Rclone -ArgumentList $a -PassThru -WindowStyle Hidden
}
function Count($d) { @(Get-ChildItem $d -File -Recurse -ErrorAction SilentlyContinue).Count }

$p = Start-P 'run1.log'; Start-Sleep 5
attrib +P "$root\docs" /S /D | Out-Null; Start-Sleep 6
Write-Host "start: local=$(Count $root) cloud=$(Count $cloud)"

# 1) remote root vanishes (like an unmounted/failed remote) for ~12 s, then returns.
Rename-Item $cloud "$Base\cloud-away"
Start-Sleep 12
Write-Host "remote missing: local=$(Count $root) (expect 50, not deleted)"
Rename-Item "$Base\cloud-away" $cloud
Start-Sleep 8
Write-Host "remote back: local=$(Count $root) cloud=$(Count $cloud)"

# 1b) remote root present but EMPTY (all files moved away) - indistinguishable from mass remote delete.
New-Item -ItemType Directory -Force "$Base\stash" | Out-Null
Move-Item "$cloud\docs\*" "$Base\stash\"
Start-Sleep 12
Write-Host "remote emptied: local=$(Count $root) (a guard would keep 50 and pause)"
Move-Item "$Base\stash\*" "$cloud\docs\" -ErrorAction SilentlyContinue
Start-Sleep 10
Write-Host "remote restored: local=$(Count $root) cloud=$(Count $cloud)"

# 2) mass local deletion of 40/50 files.
foreach ($i in 1..40) { Remove-Item "$root\docs\f$i.txt" -Force -ErrorAction SilentlyContinue }
Start-Sleep 15
Write-Host "after local mass delete: local=$(Count $root) cloud=$(Count $cloud) (a guard would keep cloud=50)"
Stop-Process -Id $p.Id -Force; Start-Sleep 1
Select-String -Path "$Base\run1.log" -Pattern 'abort|safety|threshold|too many|refus' | Select-Object -First 5 | ForEach-Object { Write-Host "  log: $($_.Line)" }
& $Rclone ondemand unregister $root --state-dir $state --force 2>&1 | Select-Object -Last 1 | ForEach-Object { Write-Host "  unregister: $_" }
