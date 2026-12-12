param(
    [string]$Action = "status",
    [switch]$Follow
)

$HostIP = "3.7.29.3" # Default fallback

# Dynamically load AWS_HOST_IP from local .env if available
$EnvPath = if (Test-Path (Join-Path $PSScriptRoot ".env")) { Join-Path $PSScriptRoot ".env" } elseif (Test-Path ".env") { ".env" } else { $null }
if ($EnvPath) {
    $envContent = Get-Content $EnvPath
    foreach ($line in $envContent) {
        if ($line -match "^\s*AWS_HOST_IP\s*=\s*(.+)\s*$") {
            $HostIP = $Matches[1].Trim()
            break
        }
    }
}

$User = "ubuntu"
$Key = if (Test-Path (Join-Path $PSScriptRoot "up-trade-vikash.pem")) { Join-Path $PSScriptRoot "up-trade-vikash.pem" } elseif (Test-Path "up-trade-vikash.pem") { "up-trade-vikash.pem" } else { "up-trade-vikash.pem" }
$SSH_CMD = "ssh -n -i `"$Key`" -o StrictHostKeyChecking=no ${User}@${HostIP}"

# Ensure correct key permissions on Windows
if (Test-Path $Key) {
    & icacls $Key /inheritance:r 2>$null | Out-Null
    & icacls $Key /remove:g Everyone "Authenticated Users" Users 2>$null | Out-Null
    & icacls $Key /grant:r "$($env:USERNAME):(R)" 2>$null | Out-Null
} else {
    Write-Host "Warning: Key file '$Key' not found. Please ensure up-trade-vikash.pem is in the project root." -ForegroundColor Yellow
}

switch ($Action) {
    "status" {
        Write-Host "=== Fetching AWS Server Status ($HostIP) ===" -ForegroundColor Cyan
        Write-Host "1. Running Containers:" -ForegroundColor Yellow
        Invoke-Expression "$SSH_CMD `"docker ps --format 'table {{.Names}}\t{{.Status}}\t{{.Ports}}'`""
        
        Write-Host "`n2. System Resource Usage:" -ForegroundColor Yellow
        Invoke-Expression "$SSH_CMD 'free -h && df -h /'"
    }
    "logs" {
        Write-Host "=== Fetching Application Logs ===" -ForegroundColor Cyan
        $TailCmd = "docker ps --filter name=app --format '{{.Names}}' | xargs -I {} docker logs --tail 50 {}"
        if ($Follow) {
            $TailCmd = "docker ps --filter name=app --format '{{.Names}}' | xargs -I {} docker logs -f --tail 50 {}"
        }
        Invoke-Expression "$SSH_CMD `"$TailCmd`""
    }
    "tunnel" {
        Write-Host "=== Opening Secure SSH Tunnels to AWS ===" -ForegroundColor Green
        Write-Host "  - Local Port 8080 -> Remote App (Dashboard)" -ForegroundColor Gray
        Write-Host "  - Local Port 5432 -> Remote Database (TimescaleDB)" -ForegroundColor Gray
        Write-Host "Press Ctrl+C to close the tunnels." -ForegroundColor Yellow
        Invoke-Expression "ssh -i $Key -N -L 8080:127.0.0.1:8080 -L 5432:127.0.0.1:5432 ${User}@${HostIP}"
    }
    "db" {
        Write-Host "=== Querying Remote Database Candle Count ===" -ForegroundColor Cyan
        $DbQuery = "docker ps --filter name=postgres --filter name=db --format '{{.Names}}' | head -n 1 | xargs -I {} docker exec -t {} psql -U postgres -d zerodha_trading -c 'SELECT COUNT(*) AS candles_5m_count FROM candles_5m; SELECT COUNT(*) AS candles_1m_count FROM candles_1m;'"
        Invoke-Expression "$SSH_CMD `"$DbQuery`""
    }
    "deploy" {
        Write-Host "=== Deploying Latest Code to AWS ($HostIP) ===" -ForegroundColor Cyan
        Invoke-Expression "$SSH_CMD `"cd /home/ubuntu/zt && git pull && docker compose up -d --build app && docker image prune -f && docker builder prune -f --keep-storage=500MB && df -h /`""
    }
    "restart" {
        Write-Host "=== Restarting Remote Docker Services ===" -ForegroundColor Red
        # Assumes docker-compose is in ~/zt or runs compose commands in zt folder if found
        $RestartCmd = "if [ -d ~/zt ]; then cd ~/zt && docker compose restart && docker image prune -f && free -h && df -h /; else docker ps -q | xargs -I {} docker restart {}; fi"
        Invoke-Expression "$SSH_CMD `"$RestartCmd`""
    }
    "cleanup" {
        Write-Host "=== Cleaning Unused Docker Images & Build Cache on AWS ===" -ForegroundColor Cyan
        Invoke-Expression "$SSH_CMD `"docker image prune -af && docker builder prune -af && df -h /`""
    }
    "race" {
        Write-Host "=== Running Go Race Detector in Docker on AWS ===" -ForegroundColor Cyan
        $RaceCmd = "docker run --rm -v /home/ubuntu/zt:/app -w /app golang:1.24-alpine sh -c 'apk add --no-cache gcc musl-dev > /dev/null 2>&1 && go test -race ./strategy/... ./execution/... ./risk/... ./selection/... ./data/... ./config/... ./scanner/... .'"
        Invoke-Expression "$SSH_CMD `"$RaceCmd`""
    }
    default {
        Write-Host "Unknown action: $Action" -ForegroundColor Red
        Write-Host "Available actions: status, logs, deploy, tunnel, db, restart, cleanup, race" -ForegroundColor Yellow
        Write-Host "Usage: .\myaws.ps1 [action] [-Follow]" -ForegroundColor Yellow
    }
}
