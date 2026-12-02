# Installs (or updates) the latest gemini-runner release for the current user (no admin needed).
#   irm https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.ps1 | iex
#
# What it does:
#   1. Downloads gemini-runner.exe into %LOCALAPPDATA%\Programs\gemini-runner and adds it to user PATH.
#   2. Writes a suggested config.json if you don't already have one (never overwrites your custom config).
#   3. Installs/updates the Claude Code skill (~/.claude/skills/gemini-runner/SKILL.md) if Claude Code
#      is present (set $env:GEMINI_RUNNER_NO_SKILL = '1' to skip).
$ErrorActionPreference = 'Stop'
$repo = 'QueenRose4444/gemini-runner'
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$asset = "gemini-runner-windows-$arch.zip"
$dest = Join-Path $env:LOCALAPPDATA 'Programs\gemini-runner'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('gemini-runner-' + [guid]::NewGuid())
New-Item -ItemType Directory -Force -Path $tmp, $dest | Out-Null
try {
    # Windows PowerShell 5.1 may not offer TLS 1.2 by default
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor 3072
    Write-Host "Downloading $asset ..."
    Invoke-WebRequest "https://github.com/$repo/releases/latest/download/$asset" -OutFile "$tmp\$asset" -UseBasicParsing
    Invoke-WebRequest "https://github.com/$repo/releases/latest/download/SHA256SUMS.txt" -OutFile "$tmp\SHA256SUMS.txt" -UseBasicParsing

    $expected = (Get-Content "$tmp\SHA256SUMS.txt" | ForEach-Object {
        $parts = $_ -split '\s+'
        if ($parts.Length -ge 2 -and ($parts[1].TrimStart('*', '.', '/') -eq $asset)) { $parts[0] }
    } | Select-Object -First 1)
    if (-not $expected) { throw "Could not find checksum for $asset in SHA256SUMS.txt" }
    $actual = (Get-FileHash "$tmp\$asset" -Algorithm SHA256).Hash
    if ($actual.ToLowerInvariant() -ne $expected.ToLowerInvariant()) {
        throw "Checksum mismatch for $asset (got $actual, expected $expected)"
    }

    Expand-Archive "$tmp\$asset" -DestinationPath $tmp -Force
    Copy-Item "$tmp\gemini-runner.exe" $dest -Force
} finally {
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
}

$exe = Join-Path $dest 'gemini-runner.exe'
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (-not $userPath) { $userPath = '' }
if (($userPath -split ';') -notcontains $dest) {
    $newPath = (($userPath.TrimEnd(';')), $dest | Where-Object { $_ }) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    $env:Path += ";$dest"
    Write-Host "Added $dest to your user PATH. Open a new terminal so other windows see it."
}

& $exe version
Write-Host "Installed to $exe"

# Write a suggested config.json only if the user doesn't have one yet
& $exe config init --if-missing

# Install or refresh the Claude Code skill if Claude Code is present
if ($env:GEMINI_RUNNER_NO_SKILL -ne '1') {
    $hasClaude = (Get-Command claude -ErrorAction SilentlyContinue) -or (Test-Path (Join-Path $HOME '.claude'))
    if ($hasClaude) {
        & $exe setup-claude
    } else {
        Write-Host 'Tip: after installing Claude Code, run "gemini-runner setup-claude" to add the Claude Code skill.'
    }
}

Write-Host 'To update later, run: gemini-runner update'
