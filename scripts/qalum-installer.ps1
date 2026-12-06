<#
.SYNOPSIS
Installs, upgrades or uninstalls qalum and its plugins (Qalum Desktop, compose) on Windows from the GitHub Releases
of developers-homelab/qalum.

.DESCRIPTION
Run it directly in the PowerShell you will use qalum from (no manual download or ExecutionPolicy change required):

    irm https://developers-homelab.github.io/qalum/install.ps1 | iex
    $env:QALUM_PLUGINS='desktop,compose'; irm https://developers-homelab.github.io/qalum/install.ps1 | iex

Or run a downloaded copy with explicit switches:

    Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; .\qalum-installer.ps1 -Plugins desktop
    .\qalum-installer.ps1 -NoPlugins [-Version <vX.Y.Z>] [-NoModifyPath] [-NoCompletion]
    .\qalum-installer.ps1 -Uninstall desktop
    .\qalum-installer.ps1 -Uninstall -All [-Force]

Run like that, the script runs in this PowerShell, so the PATH it adds holds here at once. A script cannot change
the PATH of another process: started as `powershell -ExecutionPolicy Bypass -File qalum-installer.ps1`, it runs
in a new PowerShell, and the PATH it adds reaches only terminals opened afterwards.

The script is not code-signed. Started as .\qalum-installer.ps1 after a browser download, PowerShell refuses it
("is not digitally signed") wherever the execution policy is RemoteSigned, the default of PowerShell 7.
Set-ExecutionPolicy -Scope Process lifts that for this PowerShell only, or Unblock-File qalum-installer.ps1 removes
the download mark for good.

The repository is public on GitHub, so no sign-in is required. Set GITHUB_TOKEN to raise the GitHub API rate limit.
Uninstalling needs no network access. Linux and macOS use qalum-installer.sh next to this file.

The qalum CLI is always installed or upgraded. Where it goes:
  - a qalum.exe already on PATH (or in %LOCALAPPDATA%\Programs\qalum) is upgraded where it is, after checking
    that it is the qalum CLI;
  - otherwise %LOCALAPPDATA%\Programs\qalum\qalum.exe, and that directory is added to the user's PATH.
Every download is checked against the release's SHA256SUMS before anything is replaced, and the CLI must say
"qalum v<version>". A running qalum daemon keeps the old file: the old binary is renamed aside, not
overwritten. Afterwards it runs `qalum completion install` (tab completion in the profile of every PowerShell
edition installed; run again on an upgrade, it refreshes it) and `qalum daemon autostart enable`, so the daemon
starts when the machine starts. That needs an administrator on Windows; when it fails the script says so, prints the
exact command to run in an elevated PowerShell and finishes the other steps.

Plugins (the release assets are qalum-desktop-<version>-windows-<x64|arm64>.zip and
qalum-compose-<version>-windows-<x64|arm64>.exe):
  desktop   Qalum Desktop, the CLI plugin qalum-desktop.exe, for the current user: in the cli-plugins directory
            next to the CLI (<CLI directory>\cli-plugins\qalum-desktop.exe), where `qalum desktop` finds it; a
            Start menu shortcut to it; and an entry in Settings > Apps (HKCU) that runs this script, copied to the CLI
            directory, with -Uninstall desktop. Refused while that Desktop is running.
  compose   The compose plugin, qalum-compose.exe, in the same cli-plugins directory, where `qalum compose`
            finds it; it must say the release's version. Refused while a qalum compose command runs from there.

Which plugins: -Plugins or -NoPlugins (with -Uninstall: the plugin names after it). Without them, qalum asks the way
the CLI does (docs/design/DESIGN.qalum-cli.md CD-030..CD-032), in this order: -NoInteractive / -Interactive,
QALUM_NO_INTERACTIVE (1 or true), "interactive": false in the qalum config (QALUM_CONFIG_HOME or ~\.qalum), and
whether stdin is a terminal. Interactive, it shows a numbered menu with the installed plugins marked. Not interactive,
it stops with exit code 2 and says what is missing; it never picks a default.

-Uninstall removes the plugins named (the configuration, the CLI and its daemon stay). -Uninstall -All removes every
plugin and the CLI: it turns off starting the daemon at boot, stops a running daemon, removes tab completion, the
CLI and, when its directory is left empty, that directory's user PATH entry. Interactive, it asks first; not
interactive, it needs -Force (CD-032). The configuration (keys, servers, connections) is never removed.

-WhatIf shows what would be installed or removed and where, then stops: no download, no change.

Environment (works with both `irm ... | iex` and direct execution):
  QALUM_PLUGINS              comma-separated plugins to install/upgrade (e.g. desktop,compose)
  QALUM_NO_PLUGINS           set to 1 or true to install/upgrade the CLI only
  QALUM_VERSION              release version to install (e.g. v0.8.0 or 0.8.0-rc.1)
  QALUM_INSTALL_REPO         owner/repository (default: developers-homelab/qalum)
  QALUM_INSTALL_GITHUB_API   GitHub REST API base URL (default: https://api.github.com; fallback only)
  QALUM_INSTALL_GITHUB_BASE  GitHub web base URL for release downloads (default: https://github.com)
  GITHUB_TOKEN               optional token sent only to GitHub API fallback when needed

.PARAMETER Version
The release to install: v0.8.0, 0.8.0, v0.8.1 or v0.8.0-rc.1 (a leading v is optional). Without it, the latest
non-prerelease GitHub Release.

.PARAMETER NoModifyPath
On a new install, do not add the install directory to the user's PATH.

.PARAMETER NoCompletion
Do not set up tab completion afterwards.

.PARAMETER Plugins
The plugins to install or upgrade with the CLI: desktop, compose. Several are separated by commas.

.PARAMETER NoPlugins
Install or upgrade the CLI only. Plugins already installed are left as they are.

.PARAMETER Uninstall
Uninstall the plugins named after it (e.g. -Uninstall desktop), or with -All everything.

.PARAMETER All
With -Uninstall: every plugin and the qalum CLI.

.PARAMETER Force
With -Uninstall -All: do not ask; stop a running daemon. Needed when not interactive.

.PARAMETER Interactive
Ask even when stdin is not a terminal (answers are read as lines from stdin), like the CLI's --interactive.

.PARAMETER NoInteractive
Never ask, like the CLI's --no-interactive: what is missing is an error (exit code 2).

.PARAMETER AutostartDryRun
Run `qalum daemon autostart enable --dry-run` (with -Uninstall -All: `disable --dry-run`) instead: show the boot
entry, register or remove nothing. For tests.
#>
[CmdletBinding(PositionalBinding = $false, SupportsShouldProcess)]
param(
    [string]$Version,
    [switch]$NoModifyPath,
    [switch]$NoCompletion,
    [string[]]$Plugins,
    [switch]$NoPlugins,
    [switch]$Uninstall,
    [switch]$All,
    [switch]$Force,
    [switch]$Interactive,
    [switch]$NoInteractive,
    [switch]$AutostartDryRun,
    [Parameter(ValueFromRemainingArguments)]
    [string[]]$Names
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # Windows PowerShell downloads crawl while drawing progress

$GitHubApi = if ($env:QALUM_INSTALL_GITHUB_API) { $env:QALUM_INSTALL_GITHUB_API } else { 'https://api.github.com' }
$GitHubApi = $GitHubApi.TrimEnd('/')
$GitHubBase = if ($env:QALUM_INSTALL_GITHUB_BASE) { $env:QALUM_INSTALL_GITHUB_BASE } else { 'https://github.com' }
$GitHubBase = $GitHubBase.TrimEnd('/')
$Repo = if ($env:QALUM_INSTALL_REPO) { $env:QALUM_INSTALL_REPO } else { 'developers-homelab/qalum' }
$Self = '.\qalum-installer.ps1'
$script:IsPipedInvoke = [string]::IsNullOrEmpty($PSCommandPath)
$script:DlHeaders = @{ 'User-Agent' = 'qalum-installer' }
$script:ResolvedTag = $null

function Fail([string]$Message) { throw [System.InvalidOperationException]::new($Message) }
function Say([string]$Message) { [Console]::Error.WriteLine($Message) }

function Exit-Installer([int]$Code) {
    if ($script:IsPipedInvoke) {
        $global:LASTEXITCODE = $Code
        throw [System.OperationCanceledException]::new("__QALUM_EXIT__:$Code")
    }
    exit $Code
}

# CD-031 / CD-032: a usage problem ends the script with exit code 2, before anything is changed.
function Stop-Usage([string]$Message, [string[]]$Examples) {
    Say "$([char]0x2717) $Message"
    if ($Examples) {
        Say ''
        foreach ($e in $Examples) { Say "  $e" }
    }
    Exit-Installer 2
}

# ---------------------------------------------------------------- plugins
# One entry per plugin: what the menu shows, the release asset, and how it is found, installed and removed. A new
# plugin is one more entry here.
$DesktopUninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\QalumDesktop'

$DesktopExe = 'qalum-desktop.exe'

# Plugins are programs that come with the CLI: the CLI looks for them in <directory of its executable>\cli-plugins
# (links resolved), so they go there, next to the CLI this script installs or upgrades (Find-Cli).
function Get-CliDirectory {
    $cli = Find-Cli
    if ($cli) { return (Split-Path -Parent $cli) }
    return $DefaultCliDir
}

function Get-DesktopDirectory { return (Join-Path (Get-CliDirectory) 'cli-plugins') }

# Settings > Apps runs this copy of the script to uninstall Desktop. It sits with the CLI, not in cli-plugins, which
# holds plugins only.
function Get-DesktopUninstaller { return (Join-Path (Get-CliDirectory) 'qalum-installer.ps1') }

function Get-DesktopShortcut { return (Join-Path ([Environment]::GetFolderPath('Programs')) 'Qalum Desktop.lnk') }

$ComposeExe = 'qalum-compose.exe'

function Get-PluginDirectory { return (Join-Path (Get-CliDirectory) 'cli-plugins') }

# The PIDs of the processes running this executable.
function Get-ExecutablePids([string]$ProcessName, [string]$Exe) {
    return @(Get-Process -Name $ProcessName -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -and [string]::Equals($_.Path, $Exe, [StringComparison]::OrdinalIgnoreCase) } |
        ForEach-Object { $_.Id })
}

$Catalog = @(
    [pscustomobject]@{
        Name    = 'desktop'
        Title   = 'Qalum Desktop'
        Summary = 'the desktop app for tunnels, servers, keys and Remote'
        Asset   = { param($version, $platform) "qalum-desktop-$version-$platform.zip" }
        Where   = { Join-Path (Get-DesktopDirectory) $DesktopExe }
        Changes = {
            @((Join-Path (Get-DesktopDirectory) $DesktopExe), "$(Get-DesktopUninstaller) (for Settings > Apps)", (Get-DesktopShortcut), $DesktopUninstallKey)
        }
        Running = {
            $exe = Join-Path (Get-DesktopDirectory) $DesktopExe
            @(Get-Process -Name 'qalum-desktop' -ErrorAction SilentlyContinue |
                Where-Object { $_.Path -and [string]::Equals($_.Path, $exe, [StringComparison]::OrdinalIgnoreCase) } |
                ForEach-Object { $_.Id })
        }
        Install = { param($archive, $version, $work) Install-Desktop $archive $version $work }
        Remove  = { Remove-Desktop }
    }
    [pscustomobject]@{
        Name    = 'compose'
        Title   = 'qalum compose'
        Summary = 'opens the connections a qalum-compose.yaml describes'
        Asset   = { param($version, $platform) "qalum-compose-$version-$platform.exe" }
        Where   = { Join-Path (Get-PluginDirectory) $ComposeExe }
        Changes = { @((Join-Path (Get-PluginDirectory) $ComposeExe)) }
        Running = { Get-ExecutablePids 'qalum-compose' (Join-Path (Get-PluginDirectory) $ComposeExe) }
        Install = { param($binary, $version, $work) Install-Compose $binary $version }
        Remove  = { Remove-Compose }
    }
)

function Get-Plugin([string]$Name) { return $Catalog | Where-Object { $_.Name -eq $Name } | Select-Object -First 1 }
function Test-PluginInstalled($Plugin) { return (Test-Path -LiteralPath (& $Plugin.Where) -PathType Leaf) }

# Names from the command line: comma-separated in one argument (as -File passes them) or several, any case.
function ConvertTo-PluginNames([string[]]$Given) {
    $out = @()
    foreach ($g in @($Given)) {
        foreach ($n in ("$g" -split ',')) {
            $n = $n.Trim().ToLowerInvariant()
            if (-not $n) { continue }
            if (-not (Get-Plugin $n)) {
                Stop-Usage "unknown plugin '$n' (plugins: $(($Catalog | ForEach-Object { $_.Name }) -join ', '))" @("$Self -Plugins desktop")
            }
            if ($out -notcontains $n) { $out += $n }
        }
    }
    return , $out
}

# ---------------------------------------------------------------- interactivity (CD-030)
# The first that applies decides: the switches, QALUM_NO_INTERACTIVE, "interactive": false in the qalum config
# (an unreadable config is skipped), and last whether stdin is a terminal.
function Test-Interactive {
    if ($NoInteractive) { return $false }
    if ($Interactive) { return $true }
    if ($env:QALUM_NO_INTERACTIVE -eq '1' -or $env:QALUM_NO_INTERACTIVE -eq 'true') { return $false }
    $configHome = if ($env:QALUM_CONFIG_HOME) { $env:QALUM_CONFIG_HOME } else { Join-Path $env:USERPROFILE '.qalum' }
    try {
        $config = [System.IO.File]::ReadAllText((Join-Path $configHome 'config')) | ConvertFrom-Json
        if ($config -and ($config.PSObject.Properties.Name -contains 'interactive') -and $config.interactive -is [bool] -and -not $config.interactive) {
            return $false
        }
    } catch { }
    return (-not [Console]::IsInputRedirected)
}

# One answer line from stdin (a terminal, or with -Interactive whatever stdin is). The end of input is no answer.
function Read-Answer([string]$Prompt) {
    [Console]::Error.Write($Prompt)
    $line = [Console]::In.ReadLine()
    if ($null -eq $line) {
        Say ''
        Stop-Usage 'no answer: the input ended' @()
    }
    return $line.Trim()
}

# A numbered menu of plugins, the preselected ones marked. Enter keeps the marked ones, 0 picks none, numbers pick
# exactly those. Returns the names picked.
function Read-PluginChoice([object[]]$Choices, [string[]]$Marked, [string]$Heading) {
    while ($true) {
        Say $Heading
        for ($i = 0; $i -lt $Choices.Count; $i++) {
            $p = $Choices[$i]
            $mark = if ($Marked -contains $p.Name) { 'x' } else { ' ' }
            $state = if (Test-PluginInstalled $p) { ' (installed)' } else { '' }
            Say ("  [{0}] {1}. {2,-8} {3}: {4}{5}" -f $mark, ($i + 1), $p.Name, $p.Title, $p.Summary, $state)
        }
        $answer = Read-Answer 'Numbers separated by spaces or commas, 0 for none, Enter for the marked ones: '
        if ($answer -eq '') { return , @($Marked) }
        if ($answer -eq '0') { return , @() }
        $picked = @()
        $ok = $true
        foreach ($t in ($answer -split '[\s,]+' | Where-Object { $_ })) {
            $n = 0
            if (-not [int]::TryParse($t, [ref]$n) -or $n -lt 1 -or $n -gt $Choices.Count) { $ok = $false; break }
            if ($picked -notcontains $Choices[$n - 1].Name) { $picked += $Choices[$n - 1].Name }
        }
        if ($ok) { return , $picked }
        Say "'$answer' is not a choice: give numbers from 1 to $($Choices.Count), 0 or nothing."
    }
}

# ---------------------------------------------------------------- helpers
# Prints @{ Version; Tags }: the release version in the asset names and the Go SemVer tag that carries it.
function Get-ReleaseTags([string]$Asked) {
    $v = $Asked -replace '^v', ''
    if ($v -match '^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(alpha|beta|rc)\.[1-9]\d*)?$') {
        return @{ Version = $v; Tags = @("v$v") }
    }
    return $null
}

function Resolve-LatestTagFromWeb {
    $url = "$GitHubBase/$Repo/releases/latest"
    $req = [System.Net.HttpWebRequest]::Create($url)
    $req.Method = 'HEAD'
    $req.AllowAutoRedirect = $false
    $req.UserAgent = 'qalum-installer'
    $req.Timeout = 15000
    $resp = $null
    try {
        try {
            $resp = $req.GetResponse()
        } catch [System.Net.WebException] {
            if ($_.Exception.Response) { $resp = $_.Exception.Response } else { return $null }
        }
        $code = [int]$resp.StatusCode
        if ($code -ge 300 -and $code -lt 400) {
            $loc = [string]$resp.Headers['Location']
            if ($loc -match '/releases/tag/([^/?#]+)$') {
                return [Uri]::UnescapeDataString($Matches[1])
            }
            if ($loc -match '/releases/?$') {
                return '__NO_RELEASE__'
            }
        } elseif ($code -eq 404) {
            return '__NO_RELEASE__'
        }
    } finally {
        if ($resp) { $resp.Close() }
    }
    return $null
}

function Get-HttpStatus($ErrorRecord) {
    try { return [int]$ErrorRecord.Exception.Response.StatusCode } catch { return 0 }
}

function Get-ErrorBody($ErrorRecord) {
    if ($ErrorRecord.ErrorDetails -and $ErrorRecord.ErrorDetails.Message) { return $ErrorRecord.ErrorDetails.Message }
    return $ErrorRecord.Exception.Message
}

function New-RandomHex([int]$Count) {
    $bytes = New-Object byte[] $Count
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
    return -join ($bytes | ForEach-Object { $_.ToString('x2') })
}

# Windows PowerShell 5.1's Get-FileHash honours -WhatIf and then returns nothing, so the hash is computed directly.
function Get-Sha256([string]$Path) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $stream = [System.IO.File]::OpenRead($Path)
    try { return (-join ($sha.ComputeHash($stream) | ForEach-Object { $_.ToString('x2') })) }
    finally { $stream.Dispose(); $sha.Dispose() }
}

function Test-SameDirectory([string]$Entry, [string]$Dir) {
    if (-not $Entry) { return $false }
    return ([Environment]::ExpandEnvironmentVariables($Entry).TrimEnd('\') -ieq $Dir.TrimEnd('\'))
}

# Adds $Dir to the Path value of the given HKCU\Environment key, keeping the value's kind (REG_EXPAND_SZ keeps
# %VAR% entries unexpanded). Returns $true when it changed the value.
function Add-UserPath([Microsoft.Win32.RegistryKey]$Key, [string]$Dir) {
    $raw = $Key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
    if ($raw) { $kind = $Key.GetValueKind('Path') }
    $entries = @($raw -split ';' | Where-Object { $_ -ne '' })
    foreach ($e in $entries) {
        if (Test-SameDirectory $e $Dir) { return $false }
    }
    $Key.SetValue('Path', (($entries + $Dir) -join ';'), $kind)
    return $true
}

# Removes $Dir from the user's PATH; returns $true when it was there.
function Remove-UserPath([string]$Dir) {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    try {
        if ($key.GetValueNames() -notcontains 'Path') { return $false }
        $raw = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $entries = @($raw -split ';' | Where-Object { $_ })
        $kept = @($entries | Where-Object { -not (Test-SameDirectory $_ $Dir) })
        if ($kept.Count -eq $entries.Count) { return $false }
        $key.SetValue('Path', ($kept -join ';'), $key.GetValueKind('Path'))
    } finally { $key.Close() }
    return $true
}

# Tells running programs (Explorer, and the terminals it starts) that the environment changed.
function Send-EnvironmentChange {
    try {
        if (-not ('QalumInstall.Native' -as [type])) {
            Add-Type -Namespace QalumInstall -Name Native -MemberDefinition @'
[DllImport("user32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
'@
        }
        $result = [UIntPtr]::Zero
        [void][QalumInstall.Native]::SendMessageTimeout([IntPtr]0xffff, 0x1A, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result)
    } catch {
        Say 'Open a new terminal (or sign out and in) for the PATH change to take effect.'
    }
}

# The line to run in an elevated PowerShell, with this QALUM_CONFIG_HOME when one is set.
function Format-AdminCommand([string]$Cli, [string[]]$Arguments) {
    $line = "& '" + $Cli.Replace("'", "''") + "' " + ($Arguments -join ' ')
    if ($env:QALUM_CONFIG_HOME) {
        $line = "`$env:QALUM_CONFIG_HOME = '" + $env:QALUM_CONFIG_HOME.Replace("'", "''") + "'; " + $line
    }
    return $line
}

# Runs the CLI with its output on stderr; returns its exit code. A line it writes to stderr is not an error here.
function Invoke-Cli([string]$Cli, [string[]]$Arguments) {
    $ErrorActionPreference = 'Continue'
    try { & $Cli @Arguments 2>&1 | ForEach-Object { Say "$_" } } catch { return 1 }
    return $LASTEXITCODE
}

function Get-CliJson([string]$Cli, [string[]]$Arguments) {
    $ErrorActionPreference = 'Continue'
    try { $text = & $Cli @Arguments 2>$null } catch { return $null }
    if ($LASTEXITCODE -ne 0) { return $null }
    try { return (($text -join "`n") | ConvertFrom-Json) } catch { return $null }
}

# Refuses, before anything changes, while one of these plugins runs from where it is installed.
function Assert-NotRunning([string[]]$Chosen, [string]$Doing) {
    foreach ($name in $Chosen) {
        $p = Get-Plugin $name
        $pids = @(& $p.Running)
        if ($pids.Count -gt 0) {
            Fail ("$($p.Title) is running from $(& $p.Where) (PID $($pids -join ', ')). Exit it and run this again to $Doing it; " +
                'exiting it leaves the qalum daemon and its tunnels running.')
        }
    }
}

# ---------------------------------------------------------------- Qalum Desktop
function Install-Desktop([string]$Archive, [string]$Release, [string]$Work) {
    $dir = Get-DesktopDirectory
    $exe = Join-Path $dir $DesktopExe
    $unpacked = Join-Path $Work 'desktop'
    Expand-Archive -LiteralPath $Archive -DestinationPath $unpacked -Force
    $found = @(Get-ChildItem -LiteralPath $unpacked -Recurse -File -Filter $DesktopExe)
    if ($found.Count -ne 1) { Fail "$(Split-Path -Leaf $Archive) does not hold one $DesktopExe; Qalum Desktop was not installed" }

    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $incoming = "$exe.incoming"
    Copy-Item -LiteralPath $found[0].FullName -Destination $incoming -Force
    try {
        if (Test-Path -LiteralPath $exe) { Remove-Item -LiteralPath $exe -Force }
        Move-Item -LiteralPath $incoming -Destination $exe
    } catch {
        Remove-Item -LiteralPath $incoming -Force -ErrorAction SilentlyContinue
        Fail "could not replace $exe ($($_.Exception.Message)); exit Qalum Desktop and run this again"
    }

    # Settings > Apps runs this script, copied to the CLI directory, to uninstall Desktop.
    # When invoked via `irm ... | iex`, $PSCommandPath is empty, so fetch the matching tag's script directly.
    $uninstaller = Get-DesktopUninstaller
    $entry = $true
    if ($PSCommandPath -and (Test-Path -LiteralPath $PSCommandPath)) {
        if (-not [string]::Equals([System.IO.Path]::GetFullPath($PSCommandPath), $uninstaller, [StringComparison]::OrdinalIgnoreCase)) {
            Copy-Item -LiteralPath $PSCommandPath -Destination $uninstaller -Force
        }
    } elseif ($script:ResolvedTag) {
        $uninstallerUrl = "$GitHubBase/$Repo/raw/$([Uri]::EscapeDataString($script:ResolvedTag))/scripts/qalum-installer.ps1"
        $tmpUninstaller = Join-Path $Work 'qalum-installer.ps1'
        try {
            Invoke-WebRequest -Uri $uninstallerUrl -Headers $script:DlHeaders -OutFile $tmpUninstaller -UseBasicParsing
            if ((Test-Path -LiteralPath $tmpUninstaller) -and (Get-Item -LiteralPath $tmpUninstaller).Length -gt 0) {
                Copy-Item -LiteralPath $tmpUninstaller -Destination $uninstaller -Force
            } else {
                throw 'empty response'
            }
        } catch {
            $entry = $false
            Say "Could not fetch the uninstaller script from $uninstallerUrl ($($_.Exception.Message)); Settings > Apps entry for Qalum Desktop was skipped."
        }
    } else {
        $entry = $false
        Say "This script is not a file (run from a pipe), so Settings > Apps gets no entry for Qalum Desktop; uninstall it with: $Self -Uninstall desktop"
    }

    $shortcutPath = Get-DesktopShortcut
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $shortcutPath) | Out-Null
    $shell = New-Object -ComObject WScript.Shell
    $shortcut = $shell.CreateShortcut($shortcutPath)
    $shortcut.TargetPath = $exe
    $shortcut.WorkingDirectory = $dir
    $shortcut.Description = 'Qalum Desktop'
    $shortcut.Save()

    if ($entry) {
        New-Item -Path $DesktopUninstallKey -Force | Out-Null
        $values = [ordered]@{
            DisplayName     = 'Qalum Desktop'
            DisplayVersion  = $Release
            Publisher       = 'Qalum'
            InstallLocation = $dir
            DisplayIcon     = $exe
            UninstallString = "powershell.exe -NoProfile -ExecutionPolicy Bypass -File `"$uninstaller`" -Uninstall desktop"
        }
        foreach ($name in $values.Keys) { New-ItemProperty -Path $DesktopUninstallKey -Name $name -Value $values[$name] -PropertyType String -Force | Out-Null }
        foreach ($name in @('NoModify', 'NoRepair')) { New-ItemProperty -Path $DesktopUninstallKey -Name $name -Value 1 -PropertyType DWord -Force | Out-Null }
    }
    Say "Qalum Desktop v$Release is installed: $exe (Start menu: Qalum Desktop; in a terminal: qalum desktop)"
}

# Removes only what Install-Desktop put there; cli-plugins goes when nothing else is left in it.
function Remove-Desktop {
    $dir = Get-DesktopDirectory
    $exe = Join-Path $dir $DesktopExe
    $shortcutPath = Get-DesktopShortcut
    if (Test-Path -LiteralPath $shortcutPath) {
        $target = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath).TargetPath
        if ([string]::Equals($target, $exe, [StringComparison]::OrdinalIgnoreCase)) {
            Remove-Item -LiteralPath $shortcutPath -Force
        } else {
            Say "$shortcutPath opens $target, not this Qalum Desktop; it is kept."
        }
    }
    foreach ($file in @($exe, "$exe.incoming", (Get-DesktopUninstaller))) {
        if (Test-Path -LiteralPath $file) { Remove-Item -LiteralPath $file -Force }
    }
    if (Test-Path -LiteralPath $dir) {
        $left = @(Get-ChildItem -LiteralPath $dir -Force)
        if ($left.Count -eq 0) { Remove-Item -LiteralPath $dir -Force }
        else { Say "$dir is kept: it still holds $(($left | ForEach-Object { $_.Name }) -join ', ')." }
    }
    if (Test-Path -LiteralPath $DesktopUninstallKey) { Remove-Item -LiteralPath $DesktopUninstallKey -Recurse -Force }
    Say "Qalum Desktop is uninstalled ($dir)."
}

# ---------------------------------------------------------------- qalum compose
# The compose plugin is one executable. Like the CLI, it must say the release it came from: its metadata (the command
# the CLI runs to list plugins, CD-129) carries the version.
function Get-PluginVersion([string]$Path) {
    $ErrorActionPreference = 'Continue'
    try { $text = & $Path 'qalum-cli-plugin-metadata' 2>$null } catch { return '' }
    if ($LASTEXITCODE -ne 0) { return '' }
    try { return "$((($text -join "`n") | ConvertFrom-Json).Version)" } catch { return '' }
}

function Install-Compose([string]$Binary, [string]$Release) {
    $said = Get-PluginVersion $Binary
    if ($said -ne $Release) {
        Fail "the downloaded qalum compose says version '$said', not '$Release'; qalum compose was not installed"
    }
    $dir = Get-PluginDirectory
    $exe = Join-Path $dir $ComposeExe
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $incoming = "$exe.incoming"
    Copy-Item -LiteralPath $Binary -Destination $incoming -Force
    try {
        if (Test-Path -LiteralPath $exe) { Remove-Item -LiteralPath $exe -Force }
        Move-Item -LiteralPath $incoming -Destination $exe
    } catch {
        Remove-Item -LiteralPath $incoming -Force -ErrorAction SilentlyContinue
        Fail "could not replace $exe ($($_.Exception.Message)); end the qalum compose commands running and run this again"
    }
    Say "qalum compose v$Release is installed: $exe (in a terminal: qalum compose up)"
}

# Removes only what Install-Compose put there; cli-plugins goes when nothing else is left in it.
function Remove-Compose {
    $dir = Get-PluginDirectory
    $exe = Join-Path $dir $ComposeExe
    foreach ($file in @($exe, "$exe.incoming")) {
        if (Test-Path -LiteralPath $file) { Remove-Item -LiteralPath $file -Force }
    }
    if (Test-Path -LiteralPath $dir) {
        $left = @(Get-ChildItem -LiteralPath $dir -Force)
        if ($left.Count -eq 0) { Remove-Item -LiteralPath $dir -Force }
        else { Say "$dir is kept: it still holds $(($left | ForEach-Object { $_.Name }) -join ', ')." }
    }
    Say "qalum compose is uninstalled ($exe)."
}

# ---------------------------------------------------------------- the CLI on this machine
$DefaultCliDir = Join-Path $env:LOCALAPPDATA 'Programs\qalum'

# The qalum.exe on PATH, else the one in the default directory, else $null. Links are followed.
function Find-Cli {
    $path = $null
    $cmd = Get-Command qalum -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($cmd) { $path = $cmd.Path }
    if (-not $path -and (Test-Path -LiteralPath (Join-Path $DefaultCliDir 'qalum.exe'))) {
        $path = Join-Path $DefaultCliDir 'qalum.exe'
    }
    if (-not $path) { return $null }
    $item = Get-Item -LiteralPath $path
    if ($item.LinkType -eq 'SymbolicLink' -and $item.Target) {
        $linkTarget = @($item.Target)[0]
        if ([System.IO.Path]::IsPathRooted($linkTarget)) {
            $path = [System.IO.Path]::GetFullPath($linkTarget)
        } else {
            $path = [System.IO.Path]::GetFullPath((Join-Path $item.DirectoryName $linkTarget))
        }
    }
    return $path
}

function Get-CliVersion([string]$Path) {
    try { return "$(& $Path version 2>$null)".Trim() } catch { return '' }
}

# ---------------------------------------------------------------- uninstall
function Invoke-Uninstall([string[]]$Chosen) {
    $installed = @($Catalog | Where-Object { Test-PluginInstalled $_ } | ForEach-Object { $_.Name })
    $canAsk = Test-Interactive

    if ($All) {
        $cli = Find-Cli
        if ($cli) {
            $said = Get-CliVersion $cli
            if (-not $said.StartsWith('qalum ')) { Fail "$cli is not the qalum CLI (it says '$said' to 'version'); it is left alone" }
        }
        $configHome = if ($env:QALUM_CONFIG_HOME) { $env:QALUM_CONFIG_HOME } else { Join-Path $env:USERPROFILE '.qalum' }
        if (-not $Force -and -not $WhatIfPreference -and -not $canAsk) {
            Stop-Usage 'refusing uninstall -All without -Force (non-interactive)' @("$Self -Uninstall -All -Force")
        }
        Assert-NotRunning $installed 'uninstall'
        $what = @()
        if ($cli) { $what += "the qalum CLI ($cli)" }
        if ($installed.Count -gt 0) { $what += "plugins: $($installed -join ', ')" }
        if ($what.Count -eq 0) { Say "Neither the qalum CLI nor a plugin is installed; nothing to remove."; return 0 }
        if ($WhatIfPreference) {
            Say "What if: would remove $($what -join '; ')."
            foreach ($n in $installed) { foreach ($c in (& (Get-Plugin $n).Changes)) { Say "  $c" } }
            if ($cli) {
                Say "  qalum daemon autostart disable, qalum daemon stop, qalum completion install --uninstall"
                Say "  $cli (and $(Split-Path -Parent $cli) with its user PATH entry when nothing else is left in it)"
            }
            Say "The configuration ($configHome) is kept. Preview only: nothing was changed."
            return 0
        }
        if (-not $Force) {
            Say "This removes $($what -join '; ')."
            Say "A running qalum daemon is stopped and its tunnels close. The configuration ($configHome) is kept."
            $answer = Read-Answer 'Continue? [y/N] '
            if ($answer -notmatch '^(y|yes)$') { Say 'cancelled; nothing was removed'; return 1 }
        }
        foreach ($n in $installed) { & (Get-Plugin $n).Remove }
        if (-not $cli) { Say 'No qalum CLI was found; the plugins are removed.'; return 0 }
        return (Remove-Cli $cli $configHome)
    }

    if ($Chosen.Count -eq 0) {
        if (-not $canAsk) {
            Stop-Usage 'missing required options: the plugins to uninstall (-Uninstall <plugin>[,<plugin>]), or -All' @(
                "$Self -Uninstall desktop", "$Self -Uninstall -All -Force")
        }
        $choices = @($Catalog | Where-Object { $installed -contains $_.Name })
        if ($choices.Count -eq 0) { Say 'No plugin is installed. -Uninstall -All also removes the qalum CLI.'; return 0 }
        $Chosen = Read-PluginChoice $choices @() 'Plugins to uninstall (the qalum CLI stays; -All removes it too):'
        if ($Chosen.Count -eq 0) { Say 'Nothing chosen; nothing was removed.'; return 0 }
    }
    $present = @($Chosen | Where-Object { $installed -contains $_ })
    foreach ($n in @($Chosen | Where-Object { $installed -notcontains $_ })) { Say "$((Get-Plugin $n).Title) is not installed; nothing to remove." }
    Assert-NotRunning $present 'uninstall'
    if ($WhatIfPreference) {
        foreach ($n in $present) { Say "What if: would remove $((Get-Plugin $n).Title):"; foreach ($c in (& (Get-Plugin $n).Changes)) { Say "  $c" } }
        Say 'Preview only: nothing was changed.'
        return 0
    }
    foreach ($n in $present) { & (Get-Plugin $n).Remove }
    return 0
}

# Turns off starting at boot, stops the daemon, removes completion and the CLI. Returns the exit code.
function Remove-Cli([string]$Cli, [string]$ConfigHome) {
    $dir = Split-Path -Parent $Cli
    if ($AutostartDryRun) {
        [void](Invoke-Cli $Cli @('daemon', 'autostart', 'disable', '--dry-run'))
    } else {
        $status = Get-CliJson $Cli @('daemon', 'autostart', 'status', '--json')
        if ($status -and $status.enabled) {
            $code = Invoke-Cli $Cli @('daemon', 'autostart', 'disable')
            if ($code -ne 0) {
                Say "qalum daemon autostart disable failed (exit code $code); the CLI is kept so it can be run."
                Say 'Open PowerShell with "Run as administrator", signed in as this same user, run the line below, then run'
                Say "$Self -Uninstall -All again:"
                Say ('  ' + (Format-AdminCommand $Cli @('daemon', 'autostart', 'disable')))
                return 1
            }
        }
    }
    $daemon = Get-CliJson $Cli @('daemon', 'status', '--json')
    if ($daemon -and $daemon.running) {
        if ((Invoke-Cli $Cli @('daemon', 'stop')) -ne 0) { Say 'qalum daemon stop failed; the CLI is kept.'; return 1 }
        # The daemon answers before its process is gone, and Windows will not delete a running executable.
        if ($daemon.pid) { Wait-Process -Id $daemon.pid -Timeout 30 -ErrorAction SilentlyContinue }
    }
    if ((Invoke-Cli $Cli @('completion', 'install', '--uninstall')) -ne 0) {
        Say "Tab completion was not removed; the profile block it left loads nothing once qalum is gone."
    }
    $files = @($Cli) + @(Get-ChildItem -Path "$Cli.*old" -ErrorAction SilentlyContinue | ForEach-Object { $_.FullName })
    foreach ($file in $files) {
        try { Remove-Item -LiteralPath $file -Force } catch {
            Say "$file could not be removed ($($_.Exception.Message)); a daemon of another configuration may run from it."
            return 1
        }
    }
    $left = @(Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue)
    if ($left.Count -eq 0) {
        Remove-Item -LiteralPath $dir -Force -ErrorAction SilentlyContinue
        if (Remove-UserPath $dir) { Send-EnvironmentChange; Say "Removed $dir from your user PATH." }
    } else {
        Say "$dir is kept: it still holds $(($left | ForEach-Object { $_.Name }) -join ', ')."
    }
    Say "qalum is uninstalled. The configuration ($ConfigHome) is kept."
    return 0
}

try {
    if ($PSVersionTable.PSEdition -eq 'Core' -and -not $IsWindows) {
        Fail 'this is not Windows: run qalum-installer.sh instead'
    }

    # ------------------------------------------------------------ environment overrides (for irm ... | iex)
    if (-not $Version -and $env:QALUM_VERSION) {
        $Version = $env:QALUM_VERSION.Trim()
    }
    if (-not $Uninstall) {
        if (-not $Plugins -and $env:QALUM_PLUGINS) {
            $Plugins = @($env:QALUM_PLUGINS)
        }
        if (-not $NoPlugins -and ($env:QALUM_NO_PLUGINS -eq '1' -or $env:QALUM_NO_PLUGINS -ieq 'true')) {
            $NoPlugins = $true
        }
    }

    # ------------------------------------------------------------ what was asked
    if ($Names -and -not $Uninstall) {
        Stop-Usage "unknown argument '$($Names -join ' ')'" @("$Self -Plugins desktop", "$Self -Uninstall desktop")
    }
    if ($All -and -not $Uninstall) { Stop-Usage '-All goes with -Uninstall' @("$Self -Uninstall -All") }
    if ($Plugins -and $NoPlugins) { Stop-Usage '-Plugins and -NoPlugins exclude each other' @("$Self -Plugins desktop", "$Self -NoPlugins") }
    if ($Uninstall -and $NoPlugins) { Stop-Usage '-NoPlugins is for installing; -Uninstall names the plugins to remove' @("$Self -Uninstall desktop") }
    if ($All -and ($Names -or $Plugins)) { Stop-Usage '-All removes every plugin; name none with it' @("$Self -Uninstall -All") }
    $chosen = ConvertTo-PluginNames (@($Plugins) + @($Names))

    if ($Uninstall) { Exit-Installer (Invoke-Uninstall $chosen) }

    # ------------------------------------------------------------ the platform
    # The machine's own architecture, also when this PowerShell runs emulated (x64 on ARM64, x86 on x64).
    $native = (Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment').PROCESSOR_ARCHITECTURE
    switch ($native) {
        'AMD64' { $arch = 'x64' }
        'ARM64' { $arch = 'arm64' }
        default { Fail "unsupported CPU '$native': releases exist for x64 and arm64" }
    }
    $platform = "windows-$arch"

    # ------------------------------------------------------------ the version asked for
    $asked = $null
    if ($Version) {
        $asked = Get-ReleaseTags $Version
        if (-not $asked) { Fail "'$Version' is not a release version: vX.Y.Z or vX.Y.Z-(alpha|beta|rc).N (leading v optional)" }
    }

    # ------------------------------------------------------------ which plugins (CD-030, CD-031)
    if (-not $Plugins -and -not $NoPlugins) {
        if (-not (Test-Interactive)) {
            Stop-Usage 'missing required options: -Plugins <plugin>[,<plugin>] or -NoPlugins' @(
                "$Self -Plugins desktop", "$Self -NoPlugins")
        }
        $installedNow = @($Catalog | Where-Object { Test-PluginInstalled $_ } | ForEach-Object { $_.Name })
        $chosen = Read-PluginChoice $Catalog $installedNow 'The qalum CLI is installed or upgraded. Plugins to install or upgrade with it:'
    }
    Assert-NotRunning $chosen 'upgrade'

    # ------------------------------------------------------------ an existing install
    $existing = Find-Cli
    $current = ''
    if ($existing) {
        $current = Get-CliVersion $existing
        if (-not $current.StartsWith('qalum ')) {
            Fail "$existing is not the qalum CLI (it says '$current' to 'version'); move it aside and run this again"
        }
        $target = $existing
    } else {
        $target = Join-Path $DefaultCliDir 'qalum.exe'
    }
    $dir = Split-Path -Parent $target

    if ($WhatIfPreference) {
        $release = if ($asked) { "v$($asked.Version)" } else { 'the latest release' }
        Say "What if: would download from $GitHubBase/$Repo and install qalum $release ($platform):"
        Say "  CLI      $target$(if ($current) { " (now $($current.Substring(6)))" })"
        if (-not $existing -and -not $NoModifyPath) { Say "  PATH     add $dir to the user PATH" }
        if (-not $NoCompletion) { Say '  run      qalum completion install' }
        Say "  run      qalum daemon autostart enable$(if ($AutostartDryRun) { ' --dry-run' })"
        foreach ($n in $chosen) {
            $p = Get-Plugin $n
            Say "  $($p.Name) ($($p.Title), $(& $p.Asset '<version>' $platform)):"
            foreach ($c in (& $p.Changes)) { Say "           $c" }
        }
        if ($chosen.Count -eq 0) { Say '  plugins  none' }
        Say 'Preview only: nothing was changed.'
        Exit-Installer 0
    }

    # Windows PowerShell 5.1 may not offer TLS 1.2 by default.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $probe = Join-Path $dir ".qalum.install.$PID.probe"
    try { [System.IO.File]::WriteAllText($probe, ''); Remove-Item -LiteralPath $probe -Force }
    catch { Fail "$dir is not writable: run this again in a PowerShell that can write there (e.g. as administrator)" }

    # ------------------------------------------------------------ the release
    $apiHeaders = @{
        Accept                 = 'application/vnd.github+json'
        'X-GitHub-Api-Version' = '2022-11-28'
        'User-Agent'           = 'qalum-installer'
    }
    if ($env:GITHUB_TOKEN) { $apiHeaders['Authorization'] = "Bearer $($env:GITHUB_TOKEN)" }
    $dlHeaders = $script:DlHeaders

    $api = "$GitHubApi/repos/$Repo"
    $useApiOnly = -not [string]::IsNullOrEmpty($env:QALUM_INSTALL_GITHUB_API)
    if ($asked) {
        $resolved = $asked.Version
        if (-not $useApiOnly -and $asked.Tags.Count -eq 1) {
            # Avoid anonymous GitHub REST API rate limits (60/hr): verify directly via SHA256SUMS download below.
            $tag = $asked.Tags[0]
        } else {
            $tag = $null
            foreach ($t in $asked.Tags) {
                try {
                    [void](Invoke-RestMethod -Uri "$api/releases/tags/$([Uri]::EscapeDataString($t))" -Headers $apiHeaders -UseBasicParsing)
                    $tag = $t
                    break
                } catch {
                    $st = Get-HttpStatus $_
                    if ($st -eq 403) { Fail "GitHub API answered HTTP 403 for release $t (rate limit? Set GITHUB_TOKEN and try again)" }
                    if ($st -ne 404) { Fail "GitHub API answered HTTP $st for release ${t}: $(Get-ErrorBody $_)" }
                }
            }
            if (-not $tag) { Fail "there is no release $resolved in $Repo (looked for tag $($asked.Tags -join ' '))" }
        }
    } else {
        $tag = $null
        if (-not $useApiOnly) {
            $webTag = Resolve-LatestTagFromWeb
            if ($webTag -eq '__NO_RELEASE__') { Fail "$Repo has no published release yet" }
            if ($webTag) { $tag = $webTag }
        }
        if (-not $tag) {
            try {
                $latest = Invoke-RestMethod -Uri "$api/releases/latest" -Headers $apiHeaders -UseBasicParsing
            } catch {
                $st = Get-HttpStatus $_
                if ($st -eq 404) { Fail "$Repo has no published release yet" }
                if ($st -eq 403) { Fail 'GitHub API answered HTTP 403 for latest release (rate limit? Set GITHUB_TOKEN and try again)' }
                Fail "GitHub API answered HTTP $st for latest release: $(Get-ErrorBody $_)"
            }
            $tag = [string]$latest.tag_name
            if (-not $tag) { Fail 'GitHub API response for latest release has no tag_name' }
        }
        $v = $tag -replace '^v', ''
        if ($v -match '^\d+\.\d+$') { $resolved = "$v.0" }
        elseif ($v -match '^\d+\.\d+\.\d+') { $resolved = $v }
        else { Fail "latest release tag '$tag' is not a recognized version" }
    }
    $script:ResolvedTag = $tag

    $asset = "qalum-$resolved-$platform.exe"
    if ($current -eq "qalum v$resolved") { $action = "Reinstalling qalum v$resolved" }
    elseif ($current) { $action = "Updating qalum $($current.Substring(6)) to v$resolved" }
    else { $action = "Installing qalum v$resolved" }
    Say "$action ($platform) in $target"
    foreach ($n in $chosen) { Say "With $((Get-Plugin $n).Title) v$resolved" }

    # ------------------------------------------------------------ download and check
    # Every file is downloaded and checked before anything is replaced.
    $download = "$GitHubBase/$Repo/releases/download/$([Uri]::EscapeDataString($tag))"
    $staged = Join-Path $dir ".qalum.install.$PID.exe"
    $work = Join-Path ([System.IO.Path]::GetTempPath()) "qalum-install-$PID-$(New-RandomHex 4)"
    New-Item -ItemType Directory -Force -Path $work | Out-Null
    try {
        try {
            $sums = (Invoke-WebRequest -Uri "$download/SHA256SUMS" -Headers $dlHeaders -UseBasicParsing).Content
            if ($sums -is [byte[]]) { $sums = [System.Text.Encoding]::UTF8.GetString($sums) }
        } catch {
            $st = Get-HttpStatus $_
            if ($asked -and $st -eq 404) { Fail "there is no release $resolved in $Repo (looked for tag $tag)" }
            Fail "release $tag has no SHA256SUMS (HTTP $st)"
        }
        $expectedOf = {
            param($name)
            foreach ($line in ($sums -split "`n")) {
                $f = $line.Trim() -split '\s+', 2
                if ($f.Count -eq 2 -and ($f[1] -eq $name -or $f[1] -eq "*$name")) { return $f[0].ToLowerInvariant() }
            }
            return $null
        }
        # Downloads one asset to $to and checks it; fails (nothing installed) when it is missing or differs.
        $fetch = {
            param($name, $to, $what)
            $want = & $expectedOf $name
            if (-not $want) { Fail "SHA256SUMS of release $tag has no line for ${name}: $what is not released for $platform in $resolved" }
            try {
                Invoke-WebRequest -Uri "$download/$name" -Headers $dlHeaders -OutFile $to -UseBasicParsing
            } catch {
                Remove-Item -LiteralPath $to -Force -ErrorAction SilentlyContinue
                Fail "release $tag has no $name (HTTP $(Get-HttpStatus $_)): $what may not be built for $platform in $resolved"
            }
            $got = Get-Sha256 $to
            if ($got -ne $want) {
                Remove-Item -LiteralPath $to -Force
                Fail "$name does not match SHA256SUMS (got $got, want $want); nothing was installed"
            }
        }
        $archives = @{}
        foreach ($n in $chosen) {
            $p = Get-Plugin $n
            $name = & $p.Asset $resolved $platform
            $archives[$n] = Join-Path $work $name
            & $fetch $name $archives[$n] $p.Title
        }
        & $fetch $asset $staged 'the qalum CLI'
        $said = "$(& $staged version 2>&1)".Trim()
        if ($said -ne "qalum v$resolved") {
            Remove-Item -LiteralPath $staged -Force
            Fail "the downloaded binary says '$said', not 'qalum v$resolved'; nothing was replaced"
        }

        # ------------------------------------------------------------ install the CLI
        # A running exe cannot be overwritten but can be renamed: the old file moves aside, the new one takes its name.
        $old = $null
        if (Test-Path -LiteralPath $target) {
            $old = "$target.old"
            if (Test-Path -LiteralPath $old) {
                try { Remove-Item -LiteralPath $old -Force } catch { $old = "$target.$(Get-Date -Format yyyyMMddHHmmss).old" }
            }
            Move-Item -LiteralPath $target -Destination $old
        }
        try {
            Move-Item -LiteralPath $staged -Destination $target
        } catch {
            if ($old) { Move-Item -LiteralPath $old -Destination $target -ErrorAction SilentlyContinue }
            Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
            Fail "could not put the new binary in place ($($_.Exception.Message)); the old one is unchanged"
        }
        if ($old) {
            try { Remove-Item -LiteralPath $old -Force } catch { Say "$old is still in use (a running daemon); delete it later." }
        }

        Say "qalum v$resolved is installed: $target"
        $onPath = @($env:Path -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ieq $dir.TrimEnd('\') }).Count -gt 0
        if (-not $existing -and -not $NoModifyPath) {
            $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
            try { $changed = Add-UserPath $key $dir } finally { $key.Close() }
            if ($changed) {
                Send-EnvironmentChange
                Say "Added $dir to your user PATH; new terminals will find qalum."
            }
            if (-not $onPath) { $env:Path = "$env:Path;$dir" }
        } elseif (-not (Get-Command qalum -CommandType Application -ErrorAction SilentlyContinue)) {
            # Reached by name already (its directory, or a link on PATH): nothing to add.
            Say "$dir is not on your PATH; qalum.exe is only reachable by its full path."
        }

        # ------------------------------------------------------------ tab completion
        # After the PATH step, so the check `completion install` makes (is qalum on PATH?) sees the directory just
        # added. It replaces what an earlier run wrote, so an upgrade refreshes the completion script. The binary is
        # installed either way; a completion that could not be set up is said, not a failure.
        if (-not $NoCompletion) {
            $completed = $false
            try {
                & $target completion install | ForEach-Object { Say $_ }
                $completed = ($LASTEXITCODE -eq 0)
            } catch {
                $completed = $false
            }
            if (-not $completed) { Say "Tab completion was not set up; run '$target completion install'." }
        }

        # ------------------------------------------------------------ start the daemon at boot
        # Run on every install and upgrade: the boot entry carries this binary's arguments. It needs an administrator
        # on Windows; when it fails, everything else is still installed and the exact command is printed.
        $autostart = @('daemon', 'autostart', 'enable')
        if ($AutostartDryRun) { $autostart += '--dry-run' }
        $autostartCode = Invoke-Cli $target $autostart
        if ($autostartCode -ne 0) {
            Say "qalum daemon autostart enable failed (exit code $autostartCode); the daemon will not start at boot yet."
            Say 'Starting the daemon at boot needs an administrator. Open PowerShell with "Run as administrator",'
            Say 'signed in as this same user, and run:'
            Say ('  ' + (Format-AdminCommand $target @('daemon', 'autostart', 'enable')))
        }

        # ------------------------------------------------------------ plugins
        foreach ($n in $chosen) { & (Get-Plugin $n).Install $archives[$n] $resolved $work }
    } finally {
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
        Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue
    }
    if ($current) { Say "If the qalum daemon is running, run 'qalum daemon restart': it keeps running the old version, and an older daemon may refuse the new CLI's commands until it is restarted." }
} catch [System.OperationCanceledException] {
    if ($_.Exception.Message -like '__QALUM_EXIT__:*') { return }
    [Console]::Error.WriteLine("install: $($_.Exception.Message)")
    if ($script:IsPipedInvoke) { $global:LASTEXITCODE = 1; return }
    exit 1
} catch {
    [Console]::Error.WriteLine("install: $($_.Exception.Message)")
    if ($script:IsPipedInvoke) { $global:LASTEXITCODE = 1; return }
    exit 1
}
