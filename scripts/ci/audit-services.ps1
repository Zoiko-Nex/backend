# scripts/ci/audit-services.ps1
#
# Audits all services under services/ against standard requirements:
# 1. Structure: Dockerfile, go.mod, API.INTEGRATION.md, cmd/, internal/, migrations/, seed/, scripts/
# 2. API.INTEGRATION.md completeness (Connection, Headers/Auth, Error Handling, Endpoint Matrix, >=30 lines)
# 3. go.work registration
#
# Run this directly in PowerShell to check status of all services.

$servicesDir = "d:\Internships\Zoiko\ZoikoNex\services"
$goWorkPath = "d:\Internships\Zoiko\ZoikoNex\go.work"
$requiredFiles = @("Dockerfile", "go.mod", "API.INTEGRATION.md")
$requiredDirs = @("cmd", "internal/domain", "internal/delivery", "internal/repository", "internal/usecase", "migrations", "seed", "scripts")

if (-not (Test-Path $servicesDir)) {
    Write-Error "Services directory not found at $servicesDir"
    exit 1
}

$services = Get-ChildItem -Directory $servicesDir | Where-Object { $_.Name -ne ".gitkeep" }

$results = @()
$goWorkContent = ""
if (Test-Path $goWorkPath) {
    $goWorkContent = Get-Content $goWorkPath -Raw
}

foreach ($svc in $services) {
    $svcName = $svc.Name
    $svcPath = $svc.FullName
    $missingFiles = @()
    $missingDirs = @()
    $warnings = @()
    
    # Check files
    foreach ($file in $requiredFiles) {
        $p = Join-Path $svcPath $file
        if (-not (Test-Path $p)) {
            $missingFiles += $file
        }
    }
    
    # Check dirs
    foreach ($dir in $requiredDirs) {
        $p = Join-Path $svcPath $dir
        if (-not (Test-Path $p)) {
            $missingDirs += $dir
        }
    }
    
    # Check cmd has Go files
    $cmdPath = Join-Path $svcPath "cmd"
    if (Test-Path $cmdPath) {
        $goFiles = Get-ChildItem -Path $cmdPath -Filter "*.go" -Recurse -File
        if ($goFiles.Count -eq 0) {
            $missingFiles += "Go files in cmd/"
        }
    }
    
    # Check migrations up.sql
    $migPath = Join-Path $svcPath "migrations"
    if (Test-Path $migPath) {
        $upSqls = Get-ChildItem -Path $migPath -Filter "*.up.sql" -File
        if ($upSqls.Count -eq 0) {
            $warnings += "migrations/ has no *.up.sql"
        }
    }
    
    # Check seed/SEED.md
    $seedPath = Join-Path $svcPath "seed"
    if (Test-Path $seedPath) {
        $seedMd = Join-Path $seedPath "SEED.md"
        if (-not (Test-Path $seedMd)) {
            $warnings += "seed/ has no SEED.md"
        }
    }
    
    # Check go.work
    if ($goWorkContent -and $goWorkContent -notmatch "\./services/$svcName") {
        $missingFiles += "go.work registration"
    }
    
    # Check API.INTEGRATION.md details if it exists
    $apiMdPath = Join-Path $svcPath "API.INTEGRATION.md"
    $apiCompliant = $true
    $apiErrors = @()
    if (Test-Path $apiMdPath) {
        $apiContent = Get-Content $apiMdPath
        $lineCount = $apiContent.Count
        if ($lineCount -lt 30) {
            $apiErrors += "Too short ($lineCount lines, expected >= 30)"
        }
        
        $rawText = $apiContent -join "`n"
        
        # Check required sections
        $hasConnection = $rawText -match "(?mi)^#{1,4}\s+.*connection"
        $hasAuth = $rawText -match "(?mi)^#{1,4}\s+.*(header|auth)"
        $hasError = $rawText -match "(?mi)^#{1,4}\s+.*error"
        $hasEndpoint = $rawText -match "(?mi)^#{1,4}\s+.*endpoint"
        
        if (-not $hasConnection) { $apiErrors += "Missing Connection" }
        if (-not $hasAuth) { $apiErrors += "Missing Headers/Auth" }
        if (-not $hasError) { $apiErrors += "Missing Error Handling" }
        if (-not $hasEndpoint) { $apiErrors += "Missing Endpoint Matrix" }
    } else {
        $apiErrors += "Missing API.INTEGRATION.md"
    }
    
    $isComplete = ($missingFiles.Count -eq 0 -and $missingDirs.Count -eq 0 -and $apiErrors.Count -eq 0)
    
    $results += [PSCustomObject]@{
        Name = $svcName
        IsComplete = $isComplete
        MissingFiles = $missingFiles -join ", "
        MissingDirs = $missingDirs -join ", "
        ApiErrors = $apiErrors -join "; "
        Warnings = $warnings -join ", "
    }
}

# Output as formatted list and table
$completeCount = ($results | Where-Object { $_.IsComplete -eq $true }).Count
$totalCount = $results.Count

Write-Host "=== ZOIKONEX SERVICE COMPLIANCE AUDIT ===" -ForegroundColor Cyan
Write-Host "Complete Services: $completeCount / $totalCount" -ForegroundColor Green
Write-Host ""

$results | Select-Object Name, IsComplete, MissingFiles, MissingDirs, ApiErrors | Format-Table -AutoSize
