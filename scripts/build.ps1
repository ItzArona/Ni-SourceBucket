#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$TargetOS = $env:GOOS,
    [string]$TargetArch = $env:GOARCH
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$web = Join-Path $root 'web'
$keepPath = Join-Path $web 'dist/.keep'
$savedEnv = @{}
foreach ($name in @('CGO_ENABLED', 'GOOS', 'GOARCH', 'GOWORK')) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

function Invoke-Checked {
    param([string]$Command, [string[]]$Arguments)
    Write-Host ('> ' + $Command + ' ' + ($Arguments -join ' '))
    & $Command @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw ('Command failed with exit code {0}: {1}' -f $LASTEXITCODE, $Command)
    }
}

Push-Location -LiteralPath $root
try {
    # Windows can expose multiple pnpm.cmd paths; invoke exactly one executable.
    $go = (Get-Command go -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    $node = (Get-Command node -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    $pnpmName = 'pnpm'
    if ([Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT) {
        $pnpmName = 'pnpm.cmd'
    }
    $pnpm = (Get-Command $pnpmName -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    if (-not (Test-Path -LiteralPath $keepPath -PathType Leaf)) {
        throw 'Missing tracked web/dist/.keep; restore the placeholder before building.'
    }
    $keep = [System.IO.File]::ReadAllText($keepPath)
    Invoke-Checked -Command $pnpm -Arguments @('install', '--frozen-lockfile')
    try {
        Invoke-Checked -Command $pnpm -Arguments @('--dir', $web, 'run', 'build')
    }
    finally {
        # Vite empties dist. Retain the tracked placeholder, including on failure.
        [void][System.IO.Directory]::CreateDirectory((Split-Path $keepPath -Parent))
        [System.IO.File]::WriteAllText($keepPath, $keep, [System.Text.UTF8Encoding]::new($false))
    }
    Invoke-Checked -Command $node -Arguments @((Join-Path $PSScriptRoot 'check-dist.mjs'))
    Invoke-Checked -Command $pnpm -Arguments @('--dir', $web, 'run', 'test')

    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    $hostOS = & $go env GOHOSTOS
    if ($LASTEXITCODE -ne 0) { throw 'Cannot determine Go host OS.' }
    $hostArch = & $go env GOHOSTARCH
    if ($LASTEXITCODE -ne 0) { throw 'Cannot determine Go host architecture.' }
    if ([string]::IsNullOrWhiteSpace($TargetOS)) { $TargetOS = $hostOS }
    if ([string]::IsNullOrWhiteSpace($TargetArch)) { $TargetArch = $hostArch }
    if ($TargetOS -notmatch '^[a-z0-9]+$' -or $TargetArch -notmatch '^[a-z0-9]+$') {
        throw 'Target OS and architecture must be Go target names.'
    }

    # Cross-compilation still runs tests on the host, never a foreign executable.
    $env:GOOS = $hostOS
    $env:GOARCH = $hostArch
    Invoke-Checked -Command $go -Arguments @('mod', 'verify')
    Invoke-Checked -Command $go -Arguments @('test', '-mod=readonly', '-count=1', './...')
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch
    $binary = 'ni-sourcebucket-' + $TargetOS + '-' + $TargetArch
    if ($TargetOS -eq 'windows') { $binary += '.exe' }
    $binDir = Join-Path $root 'bin'
    [void][System.IO.Directory]::CreateDirectory($binDir)
    $output = Join-Path $binDir $binary
    Invoke-Checked -Command $go -Arguments @('build', '-mod=readonly', '-trimpath', '-ldflags=-s -w', '-o', $output, './cmd/sourcebucket')
    Write-Host ('Built self-contained binary: ' + $output)
}
catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
finally {
    foreach ($name in $savedEnv.Keys) {
        [Environment]::SetEnvironmentVariable($name, $savedEnv[$name], 'Process')
    }
    Pop-Location
}
