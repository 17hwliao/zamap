param(
    [string]$Version = '0.1.0-dev',
    [string[]]$Targets = @('windows/amd64', 'windows/arm64', 'darwin/amd64', 'darwin/arm64', 'linux/amd64', 'linux/arm64')
)
$ErrorActionPreference = 'Stop'
if ($Version -notmatch '^[A-Za-z0-9._+-]+$') { throw 'Version must contain only letters, numbers, dots, +, _ or -.' }
$saved = @{}
foreach ($name in @('GOOS', 'GOARCH', 'CGO_ENABLED', 'GOMEMLIMIT')) { $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
Push-Location (Split-Path $PSScriptRoot -Parent)
try {
    $env:CGO_ENABLED = '0'
    if (-not $env:GOMEMLIMIT) { $env:GOMEMLIMIT = '3GiB' }
    New-Item -ItemType Directory -Path dist -Force | Out-Null
    foreach ($target in $Targets) {
        if ($target -notmatch '^(windows|darwin|linux)/(amd64|arm64)$') { throw "Unsupported target: $target" }
        $env:GOOS, $env:GOARCH = $target.Split('/')
        $extension = if ($env:GOOS -eq 'windows') { '.exe' } else { '' }
        $output = Join-Path dist "zamap-$($env:GOOS)-$($env:GOARCH)$extension"
        & go build -trimpath -ldflags "-s -w -X main.version=$Version" -o $output ./cmd/zamap
        if ($LASTEXITCODE -ne 0) { throw "Build failed: $target" }
        Write-Output "Built $output ($Version, CGO disabled)"
    }
} finally {
    Pop-Location
    foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process') }
}
