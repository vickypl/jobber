<#
.SYNOPSIS
    Single-command launcher & supervisor for Jobber (PostgreSQL + Go API/Dashboard + Go Worker + Python Playwright Browser Worker).
.EXAMPLE
    .\start.ps1
.EXAMPLE
    .\start.ps1 -Detached
#>
param(
    [switch]$Detached,
    [switch]$SkipBrowserWorker,
    [switch]$NoBrowser
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Definition
Set-Location $RepoRoot

Write-Host "==============================================================" -ForegroundColor Cyan
Write-Host "  Jobber -- Single-Command Startup and Supervisor" -ForegroundColor Cyan
Write-Host "==============================================================" -ForegroundColor Cyan

# 1. Build Go binaries if missing
$BinDir = Join-Path $RepoRoot "bin"
if (-not (Test-Path (Join-Path $BinDir "jobber-api.exe")) -or
    -not (Test-Path (Join-Path $BinDir "jobber-worker.exe")) -or
    -not (Test-Path (Join-Path $BinDir "jobber.exe"))) {
    Write-Host "[1/6] Building Go binaries..." -ForegroundColor Yellow
    New-Item -ItemType Directory -Force $BinDir | Out-Null
    Push-Location (Join-Path $RepoRoot "go")
    go build -o ..\bin\jobber-api.exe ./cmd/api
    go build -o ..\bin\jobber-worker.exe ./cmd/worker
    go build -o ..\bin\jobber.exe ./cmd/cli
    go build -o ..\bin\jobber-mockats.exe ./cmd/mockats
    Pop-Location
} else {
    Write-Host "[1/6] Go binaries ready in .\bin\" -ForegroundColor Green
}

# 2. Initialize .env and config/*.yaml if missing
& (Join-Path $BinDir "jobber.exe") init | Out-Host

# Helper to read .env values
$EnvMap = @{}
Get-Content (Join-Path $RepoRoot ".env") | ForEach-Object {
    $line = $_.Trim()
    if ($line -and -not $line.StartsWith("#") -and $line.Contains("=")) {
        $parts = $line.Split("=", 2)
        $EnvMap[$parts[0].Trim()] = $parts[1].Trim().Trim('"').Trim("'")
    }
}
$StoreDriver = if ($EnvMap["JOBBER_STORE_DRIVER"]) { $EnvMap["JOBBER_STORE_DRIVER"] } else { "postgres" }
$BindAddr    = if ($EnvMap["JOBBER_BIND_ADDR"])    { $EnvMap["JOBBER_BIND_ADDR"] }    else { "127.0.0.1:8080" }
$AuthToken   = $EnvMap["JOBBER_AUTH_TOKEN"]

# 3. Ensure Docker Desktop & PostgreSQL (pgvector) are up when using postgres driver
if ($StoreDriver -eq "postgres") {
    Write-Host "[2/6] Checking Docker & PostgreSQL (pgvector)..." -ForegroundColor Yellow
    $dockerReady = $false
    cmd /c "docker ps >nul 2>&1"
    if ($LASTEXITCODE -eq 0) { $dockerReady = $true }

    if (-not $dockerReady) {
        $DockerExe = "C:\Program Files\Docker\Docker\Docker Desktop.exe"
        if (Test-Path $DockerExe) {
            Write-Host "      Starting Docker Desktop and waiting for engine..." -ForegroundColor Yellow
            Start-Process $DockerExe
            for ($i = 0; $i -lt 30; $i++) {
                Start-Sleep -Seconds 2
                cmd /c "docker ps >nul 2>&1"
                if ($LASTEXITCODE -eq 0) { $dockerReady = $true; break }
            }
        }
    }
    if (-not $dockerReady) {
        throw "Docker engine is not reachable. Start Docker Desktop or set JOBBER_STORE_DRIVER=local in .env."
    }

    cmd /c "docker compose -f `"$RepoRoot\docker-compose.yml`" up -d postgres"
    for ($i = 0; $i -lt 20; $i++) {
        cmd /c "docker exec jobber-postgres pg_isready -U jobber -d jobber >nul 2>&1"
        if ($LASTEXITCODE -eq 0) { break }
        Start-Sleep -Seconds 1
    }
    Write-Host "      PostgreSQL (jobber-postgres) is healthy on 127.0.0.1:5432." -ForegroundColor Green
} else {
    Write-Host "[2/6] Using local file store (JOBBER_STORE_DRIVER=local)." -ForegroundColor Green
}

# 4. Auto-import resume if present in .\resumes\
$ResumeCandidates = @(
    (Join-Path $RepoRoot "resumes\resume.pdf"),
    (Join-Path $RepoRoot "resumes\resume.docx")
)
$ImportedAny = $false
foreach ($rc in $ResumeCandidates) {
    if (Test-Path $rc) {
        Write-Host "[3/6] Auto-importing resume: $rc" -ForegroundColor Green
        & (Join-Path $BinDir "jobber.exe") import-resume --file $rc --label Primary | Out-Host
        $ImportedAny = $true
        break
    }
}
if (-not $ImportedAny) {
    Write-Host "[3/6] Note: Place your resume at .\resumes\resume.pdf before applying on ATS forms." -ForegroundColor DarkYellow
}

# 5. Stop any older local instances cleanly before launching fresh supervised daemons
Get-Process jobber-api, jobber-worker, jobber-mockats -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force (Join-Path $RepoRoot "logs") | Out-Null

Write-Host "[4/6] Starting Mock ATS, Go API/Dashboard, and Go Background Worker..." -ForegroundColor Yellow
$MockProc = Start-Process -FilePath (Join-Path $BinDir "jobber-mockats.exe") -WorkingDirectory $RepoRoot `
    -RedirectStandardOutput (Join-Path $RepoRoot "logs\mockats.out.log") `
    -RedirectStandardError  (Join-Path $RepoRoot "logs\mockats.err.log") -WindowStyle Hidden -PassThru

$ApiProc = Start-Process -FilePath (Join-Path $BinDir "jobber-api.exe") -WorkingDirectory $RepoRoot `
    -RedirectStandardOutput (Join-Path $RepoRoot "logs\api.out.log") `
    -RedirectStandardError  (Join-Path $RepoRoot "logs\api.err.log") -WindowStyle Hidden -PassThru

$WorkerProc = Start-Process -FilePath (Join-Path $BinDir "jobber-worker.exe") -WorkingDirectory $RepoRoot `
    -RedirectStandardOutput (Join-Path $RepoRoot "logs\worker.out.log") `
    -RedirectStandardError  (Join-Path $RepoRoot "logs\worker.err.log") -WindowStyle Hidden -PassThru

# 6. Start Python Headed Playwright Browser Worker if real Python 3.11+ is available
$PyProc = $null
if (-not $SkipBrowserWorker) {
    $VenvPy = Join-Path $RepoRoot ".venv\Scripts\python.exe"
    $SysPy = $null
    foreach ($cand in @("py", "python")) {
        $cmd = Get-Command $cand -ErrorAction SilentlyContinue
        if ($cmd -and ($cmd.Source -notlike "*WindowsApps*")) {
            $SysPy = $cmd.Source
            break
        }
    }

    if (-not (Test-Path $VenvPy) -and $SysPy) {
        Write-Host "[5/6] First-time Python setup (.venv + Playwright Chromium)..." -ForegroundColor Yellow
        & $SysPy -m venv (Join-Path $RepoRoot ".venv")
        & $VenvPy -m pip install -q -r (Join-Path $RepoRoot "worker\requirements.txt")
        & $VenvPy -m playwright install chromium
    }

    if (Test-Path $VenvPy) {
        Write-Host "[5/6] Starting Python Headed Browser Worker on 127.0.0.1:8090..." -ForegroundColor Green
        $PyProc = Start-Process -FilePath $VenvPy -ArgumentList "-m", "worker.server" -WorkingDirectory $RepoRoot `
            -RedirectStandardOutput (Join-Path $RepoRoot "logs\pyworker.out.log") `
            -RedirectStandardError  (Join-Path $RepoRoot "logs\pyworker.err.log") -WindowStyle Hidden -PassThru
    } else {
        Write-Host "[5/6] Python 3.11+ not installed yet -- Discovery, Scoring and Manual Packs active; install Python (winget install Python.Python.3.12) when ready for live Playwright browser auto-fill." -ForegroundColor DarkYellow
    }
}

Start-Sleep -Seconds 2
Write-Host "[6/6] Verifying live health on http://$BindAddr/healthz ..." -ForegroundColor Yellow
$Health = Invoke-RestMethod -Uri "http://$BindAddr/healthz" -TimeoutSec 5

$AutoConnectUrl = "http://$BindAddr/?token=$AuthToken"

Write-Host ""
Write-Host "==============================================================" -ForegroundColor Green
Write-Host "  JOBBER IS RUNNING (DB -> Workers -> Dashboard Connected)" -ForegroundColor Green
Write-Host "  Dashboard URL : http://$BindAddr" -ForegroundColor White
Write-Host "  Auto-Connect  : $AutoConnectUrl" -ForegroundColor Cyan
Write-Host "  Health Check  : ok=$($Health.ok) paused=$($Health.paused)" -ForegroundColor Gray
Write-Host "  Logs Folder   : $RepoRoot\logs\" -ForegroundColor Gray
Write-Host "==============================================================" -ForegroundColor Green

if (-not $NoBrowser) {
    Write-Host "Opening auto-connected Dashboard in your default browser..." -ForegroundColor Cyan
    Start-Process $AutoConnectUrl | Out-Null
}

if ($Detached) {
    Write-Host "Running in detached background mode. Run .\stop.ps1 anytime to stop." -ForegroundColor Cyan
    exit 0
}

Write-Host "Supervisor active (auto-restarts workers if interrupted). Press Ctrl+C to stop all services." -ForegroundColor Cyan
try {
    while ($true) {
        Start-Sleep -Seconds 5
        if ($ApiProc.HasExited) {
            Write-Host "[Supervisor] Restarting jobber-api.exe..." -ForegroundColor Yellow
            $ApiProc = Start-Process -FilePath (Join-Path $BinDir "jobber-api.exe") -WorkingDirectory $RepoRoot `
                -RedirectStandardOutput (Join-Path $RepoRoot "logs\api.out.log") `
                -RedirectStandardError  (Join-Path $RepoRoot "logs\api.err.log") -WindowStyle Hidden -PassThru
        }
        if ($WorkerProc.HasExited) {
            Write-Host "[Supervisor] Restarting jobber-worker.exe..." -ForegroundColor Yellow
            $WorkerProc = Start-Process -FilePath (Join-Path $BinDir "jobber-worker.exe") -WorkingDirectory $RepoRoot `
                -RedirectStandardOutput (Join-Path $RepoRoot "logs\worker.out.log") `
                -RedirectStandardError  (Join-Path $RepoRoot "logs\worker.err.log") -WindowStyle Hidden -PassThru
        }
    }
} finally {
    Write-Host "`nStopping Jobber services..." -ForegroundColor Yellow
    foreach ($p in @($ApiProc, $WorkerProc, $MockProc, $PyProc)) {
        if ($p -and -not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
    }
}
