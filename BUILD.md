# Build Magis Bridge

Use the Go toolchain specified by go.mod (Go 1.27.4). Internet access to Go module downloads is required for a fresh checkout. No C compiler is required.

On Windows PowerShell, from the repository root:

    .\build-windows.ps1

The script verifies modules, runs tests and writes dist/MagisBridge.exe and its SHA-256. The default public release repository is MagisMods/Magis-Bridge. Override with -ReleaseRepo owner/repository when needed.

From Linux or macOS:

    go mod download
    go mod verify
    go test ./...
    CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags="-s -w -H windowsgui" -o dist/MagisBridge.exe .

Create dist first. Cross-compilation does not test Windows runtime behavior.

## GitHub Actions

Commit this directory's contents to the repository root, including .github and go.sum. The Magis Bridge workflow builds and tests on windows-2022, runs Microsoft Defender and uploads a Windows ZIP with checksums. Public release checks default to MagisMods/Magis-Bridge. Optionally set repository variable MAGIS_RELEASE_REPO to override it. A pushed vX.Y.Z tag also publishes a GitHub Release and requires repository contents write permission. Review that behavior before tagging.

The resolver also supports explicit source ZIP input for older upload-based workflows. Root checkout is preferred when no ZIP is specified. Artifact cleanup is a separate manual workflow with a preview mode.
