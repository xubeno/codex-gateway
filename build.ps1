$ErrorActionPreference="Stop"
Push-Location $PSScriptRoot
try {
    $env:CGO_ENABLED = "0"
    if (Test-Path -LiteralPath ".tools\go\bin\go.exe") {
        $env:PATH = "$PWD\.tools\go\bin;$env:PATH"
        $env:GOPATH = "$PWD\.tools\gopath"
        $env:GOCACHE = "$PWD\.tools\gocache"
    }
    if (-not (Get-Command go.exe -ErrorAction SilentlyContinue)) {throw "Go 1.26+ required"}
    go.exe run -mod=readonly ./cmd/resources
    if ($LASTEXITCODE -ne 0) { throw "Failed to build resources" }
    go.exe test -mod=readonly -tags production ./...
    if ($LASTEXITCODE -ne 0) { throw "Tests failed" }
    go.exe build -mod=readonly -trimpath -tags production -ldflags "-s -w -H windowsgui" -o bin/CodexGateway.exe .
    if ($LASTEXITCODE -ne 0) { throw "Failed to build desktop app" }
    Get-Item -LiteralPath .\bin\CodexGateway.exe | Select-Object FullName,Length
} finally { Pop-Location }
