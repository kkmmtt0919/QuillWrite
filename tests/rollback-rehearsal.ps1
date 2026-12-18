param([string[]]$Baselines = @("540195c", "15b79eb"))

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$temporary = Join-Path ([System.IO.Path]::GetTempPath()) ("quillwrite-rollback-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $temporary | Out-Null
$previousDatabase = $env:QUILLWRITE_ROLLBACK_DB
$previousExpected = $env:QUILLWRITE_EXPECT_METADATA
try {
    foreach ($baseline in $Baselines) {
        $archive = Join-Path $temporary "$baseline.zip"
        $checkout = Join-Path $temporary "baseline-$baseline"
        $database = Join-Path $temporary "fixture-$baseline.db"
        Push-Location $root
        try {
            git archive --format=zip "--output=$archive" $baseline
            if ($LASTEXITCODE -ne 0) { throw "git archive failed" }
            Expand-Archive -LiteralPath $archive -DestinationPath $checkout
            go run ./tests/fixtures/delivery-seed $database
            if ($LASTEXITCODE -ne 0) { throw "fixture creation failed" }
        } finally { Pop-Location }
        $probe = Get-Content -LiteralPath (Join-Path $PSScriptRoot "fixtures\rollback_probe.go.txt") -Raw -Encoding UTF8
        # The immediately preceding release uses incremental saves.
        $option = if ($baseline -eq "540195c") { ", WithIncrementalSave(db.ApplyChanges)" } else { "" }
        $probe.Replace("/*SAVE_OPTION*/", $option) | Set-Content -LiteralPath (Join-Path $checkout "internal\httpapi\delivery_probe_test.go") -Encoding utf8NoBOM
        $env:QUILLWRITE_ROLLBACK_DB = $database
        $env:QUILLWRITE_EXPECT_METADATA = if ($option) { "1" } else { "0" }
        Push-Location $checkout
        try {
            Write-Host "Testing baseline $baseline"
            go test ./internal/httpapi -run '^TestDeliveryRollbackProbe$' -count=1 -v
            if ($LASTEXITCODE -ne 0) { throw "rollback probe failed" }
        } finally { Pop-Location }
    }
    Write-Host "Rollback rehearsal completed. Temporary files: $temporary"
} finally {
    $env:QUILLWRITE_ROLLBACK_DB = $previousDatabase
    $env:QUILLWRITE_EXPECT_METADATA = $previousExpected
}
