# check-zn-adr-018.ps1 — ZoikoNex Lean API Governance Sentinel (Native PS)
Write-Host "--- ZoikoNex ZN-ADR-018 Governance Check ---" -ForegroundColor Cyan

$DomainsFile = ".zoiko-adr018-domains"
if (!(Test-Path $DomainsFile)) {
    Write-Error "ERROR: Governance registry $DomainsFile not found."
    exit 1
}

$Failed = $false
$Domains = Get-Content $DomainsFile

foreach ($Domain in $Domains) {
    if ($Domain -match "^#" -or [string]::IsNullOrWhiteSpace($Domain)) { continue }
    
    $SearchPath = "services/$Domain"
    if (!(Test-Path $SearchPath)) {
        Write-Warning "WARN: Domain directory $SearchPath not found. Skipping..."
        continue
    }

    # Check for the 'forbidden' string in any _test.go file within the domain
    $TestFiles = Get-ChildItem -Path $SearchPath -Filter "*_test.go" -Recurse -ErrorAction SilentlyContinue
    $Found = $false
    
    if ($TestFiles) {
        foreach ($File in $TestFiles) {
            if (Select-String -Path $File.FullName -Pattern "forbidden" -Quiet) {
                $Found = $true
                break
            }
        }
    }

    if ($Found) {
        Write-Host "✅ PASS: $Domain (Denylist test verified)" -ForegroundColor Green
    } else {
        Write-Host "❌ FAIL: $Domain (No ZN-ADR-018 denylist test found)" -ForegroundColor Red
        $Failed = $true
    }
}

Write-Host "--------------------------------------------" -ForegroundColor Cyan

if ($Failed) {
    Write-Host "RESULT: ZN-ADR-018 Governance check FAILED. See errors above." -ForegroundColor Red
    exit 1
} else {
    Write-Host "RESULT: ZN-ADR-018 Governance check PASSED." -ForegroundColor Green
    exit 0
}
