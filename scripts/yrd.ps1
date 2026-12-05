# yrd.ps1 — stackyrd CLI dispatcher (PowerShell, Windows)
# Auto-selects and execs the prebuilt binary in dist/ for this OS + arch,
# building it on demand if missing. No separate build step required.

$ErrorActionPreference = 'Stop'
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Definition
$distDir = Join-Path $scriptDir 'dist'
$moduleDir = $scriptDir

# --- Architecture detection --------------------------------------------------
$archEnv = [Environment]::GetEnvironmentVariable('PROCESSOR_ARCHITECTURE')
$arch64 = [Environment]::GetEnvironmentVariable('PROCESSOR_ARCHITEW6432')
if ([string]::IsNullOrWhiteSpace($arch64)) { $arch64 = $archEnv }
$goarch = switch -regex ($arch64) {
  'AMD64'   { 'amd64' }
  'ARM64'   { 'arm64' }
  'x86'     { '386' }
  default   { 'amd64' }
}

# --- Locate (or build) the platform binary ------------------------------------
$bin = Join-Path $distDir ("yrd_windows_" + $goarch + ".exe")

if (-not (Test-Path -Path $bin -PathType Leaf)) {
  if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error "yrd: missing prebuilt binary: $bin"
    Write-Error "yrd: install Go or run '.\scripts\build-all.sh' to build platform binaries."
    exit 1
  }
  Write-Host "yrd: building platform binary (windows/$goarch) ..."
  New-Item -ItemType Directory -Path $distDir -Force | Out-Null
  $env:GOOS="windows"
  $env:GOARCH=$goarch
  & go build -trimpath -o $bin .
}

& $bin @args
