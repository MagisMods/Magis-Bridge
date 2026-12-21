# Magis Bridge 1.1.0 preview
Use Go 1.27.4. Run go test ./... then build on Windows x64 with
```
go build -buildvcs=false -ldflags="-H=windowsgui -s -w" -o MagisBridge.exe .
```
The included workflow also builds from the repository root.
