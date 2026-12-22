$ErrorActionPreference = "Stop"
Push-Location (Join-Path $PSScriptRoot "..")
try {
    python scripts/build.py windows @args
    if ($LASTEXITCODE -ne 0) { throw "Hoptern build failed" }
} finally {
    Pop-Location
}
