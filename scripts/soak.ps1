# Soak monitor (Phase 5). Samples the running agent and its children and
# appends one CSV row per process per sample. Read-only: it never calls an
# agent method that changes anything and never touches synced folders.
#
#   powershell -ExecutionPolicy Bypass -File scripts\soak.ps1 -Hours 168            # 7-day soak
#   powershell -ExecutionPolicy Bypass -File scripts\soak.ps1 -Report soak.csv      # summary
#
# Output: %LOCALAPPDATA%\PcloudSync\soak\soak-<start>.csv unless -Out is given.
param(
  [double]$Hours = 168,
  [int]$IntervalSec = 300,
  [string]$Out = "",
  [string]$Report = ""
)
$ErrorActionPreference = "Stop"
$agent = Join-Path (Split-Path $PSScriptRoot -Parent) "app\pcs-agent.exe"

function Get-Tree {
  # The agent's process tree: keeper, core, engines, rclone, bisync runs.
  $all = Get-CimInstance Win32_Process
  $roots = @($all | Where-Object { $_.Name -eq "pcs-agent.exe" -and $_.CommandLine -match " run\b" })
  $ids = New-Object System.Collections.Generic.HashSet[int]
  foreach ($r in $roots) { [void]$ids.Add([int]$r.ProcessId) }
  do {
    $added = $false
    foreach ($p in $all) {
      if ($ids.Contains([int]$p.ParentProcessId) -and $ids.Add([int]$p.ProcessId)) { $added = $true }
    }
  } while ($added)
  foreach ($p in $all) { if ($ids.Contains([int]$p.ProcessId)) { $p } }
  $all | Where-Object { $_.Name -eq "pcs-tray.exe" }
}

function Get-Role($p) {
  $c = [string]$p.CommandLine
  if ($p.Name -eq "pcs-tray.exe") { if ($c -match " window") { return "dashboard" } return "tray" }
  if ($p.Name -eq "pcs-agent.exe") { if ($c -match " run\b") { return "keeper" } return "core" }
  if ($c -match " bisync ") { return "bisync" }
  if ($c -match " ondemand ") { return "engine" }
  if ($c -match " mount ") { return "mount" }
  return $p.Name
}

if ($Report) {
  $rows = Import-Csv $Report
  $byRole = $rows | Where-Object { $_.role -ne "agent" } | Group-Object role
  "Samples: {0}   from {1} to {2}" -f ($rows | Select-Object -ExpandProperty time -Unique).Count, $rows[0].time, $rows[-1].time
  "{0,-10} {1,8} {2,10} {3,10} {4,10} {5,10} {6,10}" -f "role", "samples", "ws_first", "ws_last", "ws_max", "hnd_first", "hnd_last"
  foreach ($g in $byRole) {
    $r = $g.Group
    $ws = $r | ForEach-Object { [double]$_.ws_mb }
    "{0,-10} {1,8} {2,10:N1} {3,10:N1} {4,10:N1} {5,10} {6,10}" -f $g.Name, $r.Count, $ws[0], $ws[-1], ($ws | Measure-Object -Maximum).Maximum, $r[0].handles, $r[-1].handles
  }
  $agentRows = $rows | Where-Object { $_.role -eq "agent" }
  "States seen: " + (($agentRows | Group-Object state | ForEach-Object { "$($_.Name)=$($_.Count)" }) -join ", ")
  "Core PID changes (restarts): " + ((($rows | Where-Object { $_.role -eq "core" } | Select-Object -ExpandProperty pid -Unique).Count) - 1)
  "Pair outcomes: " + (($agentRows | ForEach-Object { $_.pairs -split ";" } | Where-Object { $_ } | Group-Object | ForEach-Object { "$($_.Name)=$($_.Count)" }) -join ", ")
  return
}

if (-not $Out) {
  $dir = Join-Path $env:LOCALAPPDATA "PcloudSync\soak"
  New-Item -ItemType Directory -Force $dir | Out-Null
  $Out = Join-Path $dir ("soak-{0}.csv" -f (Get-Date -Format "yyyyMMdd-HHmmss"))
}
"time,role,pid,ws_mb,private_mb,handles,threads,cpu_s,state,pairs,roots" | Out-File -Encoding utf8 $Out
"Writing $Out every $IntervalSec s for $Hours h"
$end = (Get-Date).AddHours($Hours)
while ((Get-Date) -lt $end) {
  $t = Get-Date -Format "s"
  foreach ($p in Get-Tree) {
    $gp = Get-Process -Id $p.ProcessId -ErrorAction SilentlyContinue
    if (-not $gp) { continue }
    "{0},{1},{2},{3:N1},{4:N1},{5},{6},{7:N1},,," -f $t, (Get-Role $p), $p.ProcessId, ($gp.WorkingSet64 / 1MB), ($gp.PrivateMemorySize64 / 1MB),
      $gp.HandleCount, $gp.Threads.Count, $gp.TotalProcessorTime.TotalSeconds | Out-File -Append -Encoding utf8 $Out
  }
  $state = "unreachable"; $pairs = ""; $roots = ""
  try {
    $s = & $agent status 2>$null | ConvertFrom-Json
    $state = $s.summary.state
    $pairs = (@($s.pairs) | Where-Object { $_ } | ForEach-Object { "$($_.name):$($_.last_outcome)" }) -join ";"
    $roots = (@($s.roots) | Where-Object { $_ } | ForEach-Object { "$($_.name):$($_.state):w$($_.writes_waiting)" }) -join ";"
  } catch {}
  "{0},agent,,,,,,,{1},{2},{3}" -f $t, $state, $pairs, $roots | Out-File -Append -Encoding utf8 $Out
  Start-Sleep -Seconds $IntervalSec
}
"Done: $Out"
