$services = Get-ChildItem services | Where-Object { $_.PSIsContainer }
$successCount = 0
$totalCount = 0

foreach ($service in $services) {
    $name = $service.Name
    $dir = "services/$name"
    $totalCount++
    
    # Run go build in the service directory
    $process = Start-Process go -ArgumentList "build", "./..." -WorkingDirectory $dir -NoNewWindow -PassThru -Wait
    if ($process.ExitCode -eq 0) {
        Write-Host "${name}: SUCCESS" -ForegroundColor Green
        $successCount++
    } else {
        Write-Host "${name}: FAILED (ExitCode: $($process.ExitCode))" -ForegroundColor Red
    }
}

Write-Host "`nSummary: $successCount / $totalCount services build successfully." -ForegroundColor Yellow
