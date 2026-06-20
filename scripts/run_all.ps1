# run_all.ps1 — ZoikoNex Services Orchestrator
# This script runs all 18 services simultaneously on the local system.
# Logs are piped to the ./logs/ directory.

$ErrorActionPreference = "Stop"

# Define all services, their relative paths, and their default HTTP ports
$services = @(
    @{ Name = "identity-tenancy"; Path = "services/identity-tenancy"; Port = 8080 },
    @{ Name = "customer-account"; Path = "services/customer-account"; Port = 8081 },
    @{ Name = "product-catalogue-commercial"; Path = "services/product-catalogue-commercial"; Port = 8082 },
    @{ Name = "order-management-provisioning"; Path = "services/order-management-provisioning"; Port = 8083 },
    @{ Name = "finance-fabric-ledger"; Path = "services/finance-fabric-ledger"; Port = 8084 },
    @{ Name = "rating-charging"; Path = "services/rating-charging"; Port = 8085 },
    @{ Name = "partner-settlement"; Path = "services/partner-settlement"; Port = 8086 },
    @{ Name = "revenue-assurance"; Path = "services/revenue-assurance"; Port = 8087 },
    @{ Name = "tax-jurisdiction"; Path = "services/tax-jurisdiction"; Port = 8089 },
    @{ Name = "fraud-risk"; Path = "services/fraud-risk"; Port = 8090 },
    @{ Name = "custmr-lfc-kyc"; Path = "services/custmr-lfc-kyc"; Port = 8091 },
    @{ Name = "billing-invoice"; Path = "services/billing-invoice"; Port = 8092 },
    @{ Name = "evidence-ledger"; Path = "services/evidence-ledger"; Port = 8093 },
    @{ Name = "usage-ingestion-mediation"; Path = "services/usage-ingestion-mediation"; Port = 8094 },
    @{ Name = "dunning-collections-disputes"; Path = "services/dunning-collections-disputes"; Port = 8095 },
    @{ Name = "payments"; Path = "services/payments"; Port = 8096 },
    @{ Name = "integration-ecosystem"; Path = "services/integration-ecosystem"; Port = 8097 },
    @{ Name = "reporting-regulatory"; Path = "services/reporting-regulatory"; Port = 8098 }
)

# Create logs directory
$logDir = Join-Path (Get-Location) "logs"
if (-not (Test-Path $logDir)) {
    New-Item -ItemType Directory -Path $logDir | Out-Null
}

$processes = @{}

function Show-Header {
    Clear-Host
    Write-Host "========================================================================" -ForegroundColor Cyan
    Write-Host "                   ZoikoNex Local Services Orchestrator                  " -ForegroundColor Cyan
    Write-Host "========================================================================" -ForegroundColor Cyan
    Write-Host " All 18 services will run in the background. Logs redirect to ./logs/   "
    Write-Host " Ensure local Postgres and Redis are running before starting.           "
    Write-Host "========================================================================" -ForegroundColor Cyan
}

function Start-AllServices {
    Show-Header
    Write-Host "Starting all 18 services..." -ForegroundColor Yellow
    
    foreach ($svc in $services) {
        $name = $svc.Name
        $dir = $svc.Path
        $logFile = Join-Path $logDir "$name.log"
        
        Write-Host "  Starting ${name} (port $($svc.Port))..." -NoNewline
        
        # Start the service background process
        $proc = Start-Process go -ArgumentList "run", "./cmd/server" -WorkingDirectory $dir -NoNewWindow -PassThru -RedirectStandardOutput $logFile -RedirectStandardError $logFile
        
        if ($proc -and -not $proc.HasExited) {
            $processes[$name] = $proc
            Write-Host " [STARTED - PID: $($proc.Id)]" -ForegroundColor Green
        } else {
            Write-Host " [FAILED]" -ForegroundColor Red
        }
    }
    
    Write-Host "`nAll services initialized. Type 'help' to see available commands.`n" -ForegroundColor Yellow
}

function Show-Status {
    Show-Header
    Write-Host "Service Status Dashboard:" -ForegroundColor Yellow
    Write-Host "------------------------------------------------------------------------"
    Write-Host ("{0,-32} {1,-8} {2,-6} {3,-25}" -f "Service Name", "Status", "PID", "REST Endpoint")
    Write-Host "------------------------------------------------------------------------"
    
    foreach ($svc in $services) {
        $name = $svc.Name
        $proc = $processes[$name]
        $status = "OFFLINE"
        $pid = "-"
        $color = "Red"
        
        if ($proc -and -not $proc.HasExited) {
            $status = "RUNNING"
            $pid = $proc.Id
            $color = "Green"
        }
        
        Write-Host "$($name.PadRight(32))" -NoNewline
        Write-Host "$($status.PadRight(9))" -ForegroundColor $color -NoNewline
        Write-Host "$($pid.ToString().PadRight(7))" -NoNewline
        Write-Host "http://localhost:$($svc.Port)"
    }
    Write-Host "------------------------------------------------------------------------`n"
}

function Stop-AllServices {
    Write-Host "Stopping all running services..." -ForegroundColor Yellow
    foreach ($name in $processes.Keys) {
        $proc = $processes[$name]
        if ($proc -and -not $proc.HasExited) {
            Write-Host "  Stopping ${name} (PID: $($proc.Id))..." -NoNewline
            Stop-Process -Id $proc.Id -Force
            Write-Host " [STOPPED]" -ForegroundColor Green
        }
    }
    $processes.Clear()
}

# Start the services
Start-AllServices
Show-Status

# Command loop
while ($true) {
    $commandInput = Read-Host -Prompt "zn-orchestrator"
    if ([string]::IsNullOrWhiteSpace($commandInput)) {
        continue
    }
    $parts = $commandInput.Trim().Split(" ", 2)
    $cmd = $parts[0].ToLower()
    $arg = if ($parts.Length -gt 1) { $parts[1] } else { "" }
    
    switch ($cmd) {
        "status" {
            Show-Status
        }
        "stop" {
            Stop-AllServices
            Show-Status
        }
        "start" {
            Start-AllServices
            Show-Status
        }
        "restart" {
            if ($arg -eq "") {
                Write-Host "Please specify service name, e.g. 'restart identity-tenancy'" -ForegroundColor Red
            } else {
                $svc = $services | Where-Object { $_.Name -eq $arg }
                if ($svc) {
                    # Stop if running
                    $oldProc = $processes[$arg]
                    if ($oldProc -and -not $oldProc.HasExited) {
                        Write-Host "Stopping $($arg)..."
                        Stop-Process -Id $oldProc.Id -Force
                    }
                    
                    # Start
                    $logFile = Join-Path $logDir "$($arg).log"
                    $proc = Start-Process go -ArgumentList "run", "./cmd/server" -WorkingDirectory $svc.Path -NoNewWindow -PassThru -RedirectStandardOutput $logFile -RedirectStandardError $logFile
                    if ($proc -and -not $proc.HasExited) {
                        $processes[$arg] = $proc
                        Write-Host "$($arg) restarted successfully (PID: $($proc.Id))" -ForegroundColor Green
                    } else {
                        Write-Host "Failed to restart $($arg)" -ForegroundColor Red
                    }
                } else {
                    Write-Host "Unknown service: $($arg)" -ForegroundColor Red
                }
            }
        }
        "logs" {
            if ($arg -eq "") {
                Write-Host "Please specify service name, e.g. 'logs identity-tenancy'" -ForegroundColor Red
            } else {
                $logFile = Join-Path $logDir "$arg.log"
                if (Test-Path $logFile) {
                    Write-Host "Showing last 20 lines of logs for $arg (Press Ctrl+C to stop tailing):`n" -ForegroundColor Yellow
                    Get-Content $logFile -Tail 20 -Wait
                } else {
                    Write-Host "No log file found for $arg" -ForegroundColor Red
                }
            }
        }
        "help" {
            Write-Host "Available Commands:" -ForegroundColor Yellow
            Write-Host "  status           - View running services and endpoints"
            Write-Host "  logs <service>   - Tail log file of a service"
            Write-Host "  restart <service>- Restart a specific service"
            Write-Host "  stop             - Stop all running services"
            Write-Host "  start            - Start all services (if stopped)"
            Write-Host "  help             - Show this help screen"
            Write-Host "  exit             - Stop all services and exit"
        }
        "exit" {
            Stop-AllServices
            break
        }
        default {
            Write-Host "Unknown command: $cmd. Type 'help' for available commands." -ForegroundColor Red
        }
    }
}
