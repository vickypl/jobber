<#
.SYNOPSIS
    Stops all background Jobber processes (and optionally stops the PostgreSQL Docker container with -StopDocker).
#>
param([switch]$StopDocker)

$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Definition
Get-Process jobber-api, jobber-worker, jobber-mockats -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Get-CimInstance Win32_Process -Filter "Name = 'python.exe'" -ErrorAction SilentlyContinue |
    Where-Object { $_.CommandLine -like "*worker.server*" } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }

Write-Host "Stopped Jobber host processes." -ForegroundColor Green

if ($StopDocker) {
    docker compose -f (Join-Path $RepoRoot "docker-compose.yml") stop
    Write-Host "Stopped Docker Compose containers." -ForegroundColor Yellow
}
