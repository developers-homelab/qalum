<#
.SYNOPSIS
Local offline CI verification for qalum on Windows (zero GitHub Actions usage).

.DESCRIPTION
Runs the local equivalent of .github/workflows/ci.yml before pushing:
  1. Optional branch version pre-flight check (-CheckBranch main|rc|develop)
  2. Shell scripts & release-version.sh scenarios (via Git Bash when available)
  3. Workflow YAML syntax check (+ actionlint when installed)
  4. PowerShell installer syntax & -WhatIf check
  5. Go gofmt, vet (unit + integration tags), build, and unit tests (CN-071 clean checkout)
  6. .NET Desktop unit tests (Release)
  7. Web Console build + CN-072 embedded assets test (auto-cleans dist afterwards)
  8. Docusaurus documentation site typecheck & build
  9. Optional Docker image build (-Docker) and Go integration tests (-Integration)
#>
[CmdletBinding()]
param(
    [switch]$Fast,
    [switch]$Docker,
    [switch]$Integration,
    [ValidateSet('', 'main', 'rc', 'develop')]
    [string]$CheckBranch = '',
    [switch]$SkipDesktop,
    [switch]$SkipDocs
)

$ErrorActionPreference = 'Stop'
$repoRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))

function Write-Step([string]$Title) {
    Write-Host ""
    Write-Host "==> $Title" -ForegroundColor Cyan
}

function Invoke-Checked([string]$FilePath, [string[]]$Arguments) {
    & $FilePath @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Command failed ($LASTEXITCODE): $FilePath $($Arguments -join ' ')"
    }
}

function Clear-ConsoleDist {
    $distDir = Join-Path $repoRoot 'internal/server/transport/console/assets/dist'
    if (Test-Path -LiteralPath $distDir) {
        Get-ChildItem -LiteralPath $distDir -Force | Where-Object { $_.Name -ne '.gitkeep' } | Remove-Item -Recurse -Force
    }
}

function Find-GitBash {
    $candidates = @(
        'C:\Program Files\Git\bin\bash.exe',
        'C:\Program Files (x86)\Git\bin\bash.exe'
    )
    foreach ($c in $candidates) {
        if (Test-Path -LiteralPath $c) { return $c }
    }
    $cmd = Get-Command 'bash' -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    return $null
}

Push-Location $repoRoot
try {
    $gitBash = Find-GitBash

    if ($CheckBranch) {
        Write-Step "Version pre-flight check (--check-branch $CheckBranch)"
        if (-not $gitBash) { throw 'Git Bash is required to run ci/release-version.sh' }
        Invoke-Checked $gitBash @('ci/release-version.sh', '--check-branch', $CheckBranch)
    }

    if ($gitBash) {
        Write-Step 'Shell syntax & release-version.sh unit tests'
        Invoke-Checked $gitBash @('-n', 'ci/release-version.sh', 'ci/build-binaries.sh', 'ci/bump-version.sh', 'ci/test/release-version.sh', 'ci/verify-local.sh', 'scripts/qalum-installer.sh')
        Invoke-Checked $gitBash @('ci/test/release-version.sh')
    } else {
        Write-Warning 'Git Bash not found; skipping shell script unit tests.'
    }

    Write-Step 'Workflow YAML syntax & actionlint check'
    $python = Get-Command 'python' -ErrorAction SilentlyContinue
    if ($python) {
        Invoke-Checked $python.Source @('-c', "import glob, sys; import yaml; [yaml.safe_load(open(f, encoding='utf-8')) for f in sorted(glob.glob('.github/workflows/*.yml'))]; print('Workflow YAML OK')")
    }
    $actionlint = Get-Command 'actionlint' -ErrorAction SilentlyContinue
    if ($actionlint) {
        Invoke-Checked $actionlint.Source @()
    } else {
        Write-Host '  (actionlint not installed on PATH; install via `go install github.com/rhysd/actionlint/cmd/actionlint@latest` for deep workflow linting)' -ForegroundColor DarkGray
    }

    Write-Step 'PowerShell installer syntax & -WhatIf validation'
    $tokens = $null
    $parseErrors = $null
    [void][System.Management.Automation.Language.Parser]::ParseFile((Join-Path $repoRoot 'scripts/qalum-installer.ps1'), [ref]$tokens, [ref]$parseErrors)
    if ($parseErrors -and $parseErrors.Count -gt 0) {
        throw "scripts/qalum-installer.ps1 parse errors: $($parseErrors | Out-String)"
    }
    Invoke-Checked 'powershell' @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', 'scripts/qalum-installer.ps1', '-NoPlugins', '-Version', 'v0.8.0', '-WhatIf')
    Invoke-Checked 'powershell' @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', 'scripts/qalum-installer.ps1', '-NoPlugins', '-Version', '0.8.0-rc.1', '-WhatIf')

    Write-Step 'Go format, vet, build & unit tests (CN-071 clean checkout)'
    Clear-ConsoleDist
    $unformatted = & gofmt -l .
    if ($unformatted) {
        throw "gofmt would reformat:`n$($unformatted -join "`n")"
    }
    Invoke-Checked 'go' @('vet', './...')
    Invoke-Checked 'go' @('vet', '-tags', 'integration', './...')
    Invoke-Checked 'go' @('build', './...')
    Invoke-Checked 'go' @('test', '-count=1', './...')

    if ($Integration) {
        Write-Step 'Go integration tests'
        Invoke-Checked 'go' @('test', '-count=1', '-tags', 'integration', './...')
    }

    if (-not $SkipDesktop) {
        Write-Step 'Desktop unit tests (.NET 10)'
        Push-Location (Join-Path $repoRoot 'desktop')
        try {
            Invoke-Checked 'dotnet' @('test', 'Qalum.Desktop.slnx', '-c', 'Release', '--artifacts-path', 'artifacts/ci-test')
        } finally {
            Pop-Location
        }
    }

    Write-Step 'Web Console build & CN-072 embedded release check'
    Push-Location (Join-Path $repoRoot 'web/console')
    try {
        if (-not $Fast -or -not (Test-Path -LiteralPath 'node_modules')) {
            Invoke-Checked 'npm' @('ci')
        }
        Invoke-Checked 'npm' @('run', 'build')
    } finally {
        Pop-Location
    }
    $env:QALUM_RELEASE = '1'
    try {
        Invoke-Checked 'go' @('test', '-count=1', './internal/server/transport/console/assets/')
    } finally {
        Remove-Item Env:QALUM_RELEASE -ErrorAction SilentlyContinue
        Clear-ConsoleDist
    }

    if (-not $SkipDocs) {
        Write-Step 'Docusaurus docs website typecheck & build'
        Push-Location (Join-Path $repoRoot 'docs/website')
        try {
            if (-not $Fast -or -not (Test-Path -LiteralPath 'node_modules')) {
                Invoke-Checked 'npm' @('ci')
            }
            Invoke-Checked 'npm' @('run', 'typecheck')
            Invoke-Checked 'npm' @('run', 'build')
        } finally {
            Pop-Location
        }
    }

    if ($Docker) {
        Write-Step 'Docker image build verification'
        Invoke-Checked 'docker' @('build', '--file', 'deployments/docker/Dockerfile', '--tag', 'qalum-server:local-ci', '.')
    }

    Write-Host ""
    Write-Host "All local CI checks passed." -ForegroundColor Green
} finally {
    Clear-ConsoleDist
    Pop-Location
}
