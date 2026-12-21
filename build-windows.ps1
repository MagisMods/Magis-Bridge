param(
    [string]$ReleaseRepo = "MagisMods/Magis-Bridge",
    [switch]$SkipTests
)
$ErrorActionPreference = "Stop"
Set-Location $PSScriptRoot
if ($ReleaseRepo -and $ReleaseRepo -cnotmatch '^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$') {
    throw "ReleaseRepo must be owner/repository."
}
$oldOS = $env:GOOS
$oldArch = $env:GOARCH
$oldCGO = $env:CGO_ENABLED
try {
    $env:GOOS = ""
    $env:GOARCH = ""
    $env:CGO_ENABLED = "0"
    go version
    if ($LASTEXITCODE) { throw "Go is unavailable." }
    go mod download
    if ($LASTEXITCODE) { throw "Dependency download failed." }
    go mod verify
    if ($LASTEXITCODE) { throw "Dependency verification failed." }
    if (-not $SkipTests) {
        go test ./...
        if ($LASTEXITCODE) { throw "Tests failed." }
    }
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $flags = "-s -w -H windowsgui"
    if ($ReleaseRepo) { $flags += " -X main.releaseRepo=$ReleaseRepo" }
    New-Item -ItemType Directory -Force dist | Out-Null
    go build -trimpath -buildvcs=false -ldflags $flags -o dist/MagisBridge.exe .
    if ($LASTEXITCODE) { throw "Windows build failed." }
    (Get-FileHash dist/MagisBridge.exe -Algorithm SHA256).Hash.ToLower() |
        Set-Content -Encoding ascii dist/MagisBridge.exe.sha256
    Write-Host "Built dist/MagisBridge.exe"
} finally {
    $env:GOOS = $oldOS
    $env:GOARCH = $oldArch
    $env:CGO_ENABLED = $oldCGO
}
