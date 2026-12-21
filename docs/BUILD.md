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

## GitHub Actions (upload a ZIP and it does the rest)

Upload the source ZIP to the repository. The Bridge workflow then:

1. Finds the newest uploaded ZIP and reads its version.
2. Replaces the old source in the repository: it deletes older ZIPs, keeps the new one as `Magis-Bridge Beta vX.Y.Z (Source).zip`, and puts the README and these guides in the main folder.
3. Builds and tests the app from that ZIP on windows-2022, runs Microsoft Defender and packages `MagisBridge-Windows-x64.zip` with checksums.
4. Publishes a GitHub release tagged `vX.Y.Z` with the change log from `docs/REMAINING_FEATURES.md`.

Only the README and the `docs` folder are unpacked into the repository, so the source files stay inside the ZIP. The `.github` folder in the ZIP is never unpacked, so copy a new `Bridge.yml` into `.github/workflows` by hand when one is provided.

Needs repository contents write and actions write permission for the workflow (Settings, Actions, General, Workflow permissions). Optional variables: `MAGIS_RELEASE_REPO`, `MAGIS_UPDATE_PUBKEY`, `MAGIS_OFFICIAL_KEYS`. Signing secrets are described in SIGNING.md. Artifact cleanup is a separate manual workflow with a preview mode.
