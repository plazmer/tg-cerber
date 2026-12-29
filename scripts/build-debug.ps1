$ErrorActionPreference = 'Stop'
$oldOS, $oldArch, $oldCGO = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CGO_ENABLED = '0'
    foreach ($target in 'windows-amd64', 'linux-amd64', 'linux-arm64') {
        $env:GOOS, $env:GOARCH = $target.Split('-')
        $file = if ($env:GOOS -eq 'windows') { 'cerber-debug.exe' } else { "cerber-debug-$target" }
        go build -gcflags="all=-N -l" -ldflags="-X main.buildMode=debug" -o "dist/$file" ./cmd/bot
        if ($LASTEXITCODE -ne 0) { throw "Build failed for $target" }
        Write-Host "Built dist/$file"
    }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $oldOS, $oldArch, $oldCGO
    Pop-Location
}
