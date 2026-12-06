<#
.SYNOPSIS
Build Qalum Desktop only: tests, a self-contained single-file publish per runtime, and the Desktop packages.

.DESCRIPTION
Desktop is a plugin: this never builds, copies or packages the qalum CLI. The release attaches the same packages
(.github/workflows/release.yml) and the qalum installer (scripts/qalum-installer.ps1|sh) installs them. Nothing is installed or
uploaded here.

Outputs:
  desktop/artifacts/publish/<rid>/            the single-file publish (and its .pdb files)
  desktop/artifacts/packages/qalum-desktop-<version>-<windows|linux|darwin>-<arch>.zip|.tar.gz, SHA256SUMS
#>
[CmdletBinding()]
param(
    [ValidateSet('win-x64','win-arm64','linux-x64','linux-arm64','osx-x64','osx-arm64')]
    [string[]]$Runtime = @('win-x64','win-arm64','linux-x64','linux-arm64','osx-x64','osx-arm64'),
    [string]$Version,
    [switch]$SkipTests,
    [switch]$NoArchive
)
$ErrorActionPreference = 'Stop'
$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
if (-not $Version) {
    # Desktop carries the version the product is heading for, from the CLI source like every other build.
    $match = [regex]::Match((Get-Content -Raw (Join-Path $repoRoot 'internal/cli/commands/root.go')), 'var version = "v([^"]+)"')
    if (-not $match.Success) { throw 'Cannot find the version in internal/cli/commands/root.go.' }
    $Version = $match.Groups[1].Value
}
if ($Version -notmatch '^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$') { throw "Invalid version: $Version" }
function Invoke-Checked([string]$Command, [string[]]$Arguments) {
    & $Command @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Command failed ($LASTEXITCODE)." }
}
Push-Location (Join-Path $repoRoot 'desktop')
try {
    if (-not $SkipTests) { Invoke-Checked 'dotnet' @('test','Qalum.Desktop.slnx','-c','Release') }
    foreach ($rid in $Runtime) {
        $destination = Join-Path $repoRoot "desktop/artifacts/publish/$rid"
        # A stale multi-file publish must not survive next to the single file.
        if (Test-Path -LiteralPath $destination) { Remove-Item -LiteralPath $destination -Recurse -Force }
        Invoke-Checked 'dotnet' @('publish','src/Qalum.Desktop/Qalum.Desktop.csproj','-c','Release','-r',$rid,
            '--self-contained','true','--artifacts-path',(Join-Path $repoRoot 'desktop/artifacts/build'),
            '-p:PublishAot=false','-p:PublishSingleFile=true','-p:IncludeNativeLibrariesForSelfExtract=true',
            "-p:Version=$Version","-p:InformationalVersion=v$Version",'-o',$destination)
    }
    if (-not $NoArchive) {
        Invoke-Checked 'python' (@((Join-Path $PSScriptRoot 'package.py'),'--version',$Version,'--runtime') + $Runtime)
    }
} finally {
    Pop-Location
}
