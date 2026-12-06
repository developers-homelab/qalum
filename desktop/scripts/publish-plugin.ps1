<#
.SYNOPSIS
Publish Qalum Desktop as the CLI plugin qalum-desktop(.exe) into a cli-plugins directory (development).

.DESCRIPTION
The development convention: every plugin's build writes qalum-<name>(.exe) to the repo's bin/cli-plugins, next to
bin/qalum(.exe), because the CLI looks for plugins in <directory of the CLI executable>/cli-plugins. This publishes
one self-contained single file for one runtime to desktop/artifacts/plugin/<rid>/ and copies it to -Destination.
Nothing else is built (no tests, no packages, no CLI) and nothing is installed.

If Qalum Desktop is running from -Destination, Windows keeps the file in use: close it first. The copy fails with
that message and the old file stays.

.PARAMETER Destination
The cli-plugins directory. Default: <repo>/bin/cli-plugins.

.PARAMETER Runtime
The .NET runtime identifier. Default: this machine's (win-x64, win-arm64, linux-x64, linux-arm64, osx-x64, osx-arm64).

.PARAMETER Version
Default: the CLI's version from internal/cli/commands/root.go, as build.ps1 does.

.EXAMPLE
desktop/scripts/publish-plugin.ps1
desktop/scripts/publish-plugin.ps1 -Destination D:\scratch\cli-plugins
#>
[CmdletBinding()]
param(
    [string]$Destination,
    [ValidateSet('win-x64','win-arm64','linux-x64','linux-arm64','osx-x64','osx-arm64')]
    [string]$Runtime,
    [string]$Version
)
$ErrorActionPreference = 'Stop'
$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
if (-not $Destination) { $Destination = Join-Path $repoRoot 'bin/cli-plugins' }
$Destination = [IO.Path]::GetFullPath($Destination)
if (-not $Runtime) {
    $os = if ($IsLinux) { 'linux' } elseif ($IsMacOS) { 'osx' } else { 'win' }
    $arch = if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq 'Arm64') { 'arm64' } else { 'x64' }
    $Runtime = "$os-$arch"
}
if (-not $Version) {
    $match = [regex]::Match((Get-Content -Raw (Join-Path $repoRoot 'internal/cli/commands/root.go')), 'var version = "v([^"]+)"')
    if (-not $match.Success) { throw 'Cannot find the version in internal/cli/commands/root.go.' }
    $Version = $match.Groups[1].Value
}
if ($Version -notmatch '^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$') { throw "Invalid version: $Version" }

$name = 'qalum-desktop' + $(if ($Runtime.StartsWith('win')) { '.exe' } else { '' })
# Its own publish directory: desktop/artifacts/publish/<rid> belongs to build.ps1 and may hold a running Desktop.
$publish = Join-Path $repoRoot "desktop/artifacts/plugin/$Runtime"
if (Test-Path -LiteralPath $publish) { Remove-Item -LiteralPath $publish -Recurse -Force }
& dotnet publish (Join-Path $repoRoot 'desktop/src/Qalum.Desktop/Qalum.Desktop.csproj') -c Release -r $Runtime `
    --self-contained true --artifacts-path (Join-Path $repoRoot 'desktop/artifacts/build') `
    -p:PublishAot=false -p:PublishSingleFile=true -p:IncludeNativeLibrariesForSelfExtract=true `
    "-p:Version=$Version" "-p:InformationalVersion=v$Version" -o $publish
if ($LASTEXITCODE -ne 0) { throw "dotnet publish failed ($LASTEXITCODE)." }
$built = Join-Path $publish $name
if (-not (Test-Path -LiteralPath $built -PathType Leaf)) { throw "The publish did not produce $name." }

New-Item -ItemType Directory -Force $Destination | Out-Null
$target = Join-Path $Destination $name
try { Copy-Item -LiteralPath $built -Destination $target -Force }
catch [System.IO.IOException] {
    throw "Cannot replace ${target}: $($_.Exception.Message) Close Qalum Desktop started from there, then run this again."
}
if ($IsLinux -or $IsMacOS) { & chmod 755 $target }
Write-Output "$target ($((Get-Item -LiteralPath $target).Length) bytes, v$Version, $Runtime)"
