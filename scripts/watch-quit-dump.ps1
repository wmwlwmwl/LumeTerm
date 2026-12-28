# watch-quit-dump.ps1 - auto-capture goroutine dump on quit hang (wails#6375 triage aid)
#
# Background: on quit, all [Quit] log lines finish and main() returns, yet the process
# can still hang inside runtime.exit/ExitProcess (the fatal throw has nowhere to write
# in a windowsgui build). This script watches lumeterm.log: when the last line is
# "[Quit] main() about to return" and the matching process is still alive past the
# grace period (a clean exit takes milliseconds; being alive = hung), it attaches
# delve, dumps all goroutine stacks, archives them, then kills the hung process.
#
# Usage (start in any terminal before reproducing, keep it running):
#   powershell -ExecutionPolicy Bypass -File scripts\watch-quit-dump.ps1
# Optional params:
#   -LogPath    log path (default <repo>\bin\lumeterm.log)
#   -ProcNames  process names (default LumeTerm-debug-quitprobe, LumeTerm)
#   -GraceSec   grace seconds (default 30)
# Dumps are saved to <log dir>\quit-dump-<timestamp>.txt; the script keeps watching.

param(
    [string]$LogPath = "",
    [string[]]$ProcNames = @("LumeTerm-debug-quitprobe", "LumeTerm"),
    [int]$GraceSec = 30
)

$ErrorActionPreference = "SilentlyContinue"

if ($LogPath -eq "") {
    $repoRoot = Split-Path -Parent $PSScriptRoot
    $LogPath = Join-Path $repoRoot "bin\lumeterm.log"
}

$dlv = Join-Path $env:USERPROFILE "go\bin\dlv.exe"
if (-not (Test-Path $dlv)) { $dlv = "dlv" }  # fall back to PATH
if (-not (Test-Path $dlv) -and -not (Get-Command $dlv -ErrorAction SilentlyContinue)) {
    Write-Host "[watch] delve not found ($env:USERPROFILE\go\bin\dlv.exe). Install: go install github.com/go-delve/delve/cmd/dlv@latest"
    exit 1
}

Write-Host "[watch] log: $LogPath"
Write-Host "[watch] processes: $($ProcNames -join ', ')"
Write-Host "[watch] ready - use the app normally; on a hang this script auto-dumps and cleans up. Ctrl+C to stop."

$armTime = $null
$initFile = Join-Path $env:TEMP "dlv-quit-dump.init"
Set-Content -Path $initFile -Value "goroutines -t`nexit"

while ($true) {
    Start-Sleep -Seconds 3

    $proc = Get-Process -Name $ProcNames -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $proc) { $armTime = $null; continue }

    $last = Get-Content -Path $LogPath -Tail 1 -ErrorAction SilentlyContinue
    if ($last -notmatch '\[Quit\] main\(\) about to return') { $armTime = $null; continue }

    if ($null -eq $armTime) {
        $armTime = Get-Date
        Write-Host "[watch] $(Get-Date -Format HH:mm:ss) quit-final log seen, PID $($proc.Id) still alive, grace ${GraceSec}s..."
        continue
    }

    if (((Get-Date) - $armTime).TotalSeconds -lt $GraceSec) { continue }

    Write-Host "[watch] $(Get-Date -Format HH:mm:ss) hung (alive > ${GraceSec}s), capturing stack PID=$($proc.Id)"

    $stamp = Get-Date -Format "yyyyMMdd-HHmmss"
    $out = Join-Path (Split-Path -Parent $LogPath) "quit-dump-$stamp.txt"

    "=== quit-hang dump $stamp ==="                                  | Out-File $out
    "PID: $($proc.Id)  Name: $($proc.ProcessName)"                  | Out-File $out -Append
    "Threads: $($proc.Threads.Count)  StartTime: $($proc.StartTime)" | Out-File $out -Append
    "--- log tail ---"                                              | Out-File $out -Append
    Get-Content $LogPath -Tail 15                                   | Out-File $out -Append
    "--- delve goroutines ---"                                      | Out-File $out -Append

    $dump = & $dlv attach $proc.Id --init $initFile --allow-non-terminal-interactive=true 2>&1
    $dump | Out-File $out -Append

    Write-Host "[watch] stack saved: $out ($(($dump | Measure-Object -Line).Lines) lines)"

    Stop-Process -Id $proc.Id -Force
    Write-Host "[watch] hung process cleaned up, still watching."
    $armTime = $null
}
