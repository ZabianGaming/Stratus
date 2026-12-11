# Disposable proof: can a CFAPI sync root be exposed at a stable drive letter?
# A) register the sync root at the ROOT of a `subst` drive letter;
# B) register the sync root at a normal NTFS folder and access it through a `subst` letter.
# Local fixtures only; removes the subst letter and unregisters roots at the end.
param([Parameter(Mandatory)] [string] $Rclone, [Parameter(Mandatory)] [string] $Base, [string] $Letter = 'Q:')
$ErrorActionPreference = 'Continue'
New-Item -ItemType Directory -Force "$Base\cloud\docs", "$Base\rootA", "$Base\rootB" | Out-Null
foreach ($i in 1..3) { [IO.File]::WriteAllText("$Base\cloud\docs\d$i.txt", "doc $i") }
function Start-P($remote, $local, $state, $log) {
    $a = @('ondemand', $remote, $local, '--state-dir', $state, '--no-shell', '--log-file', $log, '-v') | ForEach-Object { '"' + $_ + '"' }
    Start-Process $Rclone -ArgumentList $a -PassThru -WindowStyle Hidden
}

# A) sync root = drive root of subst letter
subst $Letter "$Base\rootA"
$p = Start-P "$Base\cloud" "$Letter/" "$Base\stateA" "$Base\A.log"; Start-Sleep 6
$alive = -not $p.HasExited
Write-Host "A subst-root provider alive: $alive; placeholder visible: $(Test-Path "$Letter\docs\d1.txt")"
Get-Content "$Base\A.log" -ErrorAction SilentlyContinue | Select-String 'ERROR|error|fail' | Select-Object -First 3 | ForEach-Object { Write-Host "  A log: $_" }
if ($alive) { Stop-Process -Id $p.Id -Force }
& $Rclone ondemand unregister "$Letter/" --state-dir "$Base\stateA" --force 2>&1 | Select-Object -Last 1 | ForEach-Object { Write-Host "  A unregister: $_" }
subst $Letter /D

# B) sync root = NTFS folder; letter is an alias
$p = Start-P "$Base\cloud" "$Base\rootB" "$Base\stateB" "$Base\B.log"; Start-Sleep 6
subst $Letter "$Base\rootB"
try { $t = [IO.File]::ReadAllText("$Letter\docs\d2.txt"); Write-Host "B hydrate via alias: $($t -eq 'doc 2')" } catch { Write-Host "B hydrate via alias: FAIL $($_.Exception.Message)" }
try { [IO.File]::WriteAllText("$Letter\docs\via-alias.txt", 'alias write'); Start-Sleep 8; Write-Host "B write via alias uploaded: $(Test-Path "$Base\cloud\docs\via-alias.txt")" } catch { Write-Host "B write via alias: FAIL $($_.Exception.Message)" }
subst $Letter /D
Stop-Process -Id $p.Id -Force; Start-Sleep 1
& $Rclone ondemand unregister "$Base\rootB" --state-dir "$Base\stateB" --force 2>&1 | Select-Object -Last 1 | ForEach-Object { Write-Host "  B unregister: $_" }
