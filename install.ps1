# Installs (or updates) gemini-runner for the current user (no admin needed).
#   irm https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.ps1 | iex
#
# What it does:
#   1. Downloads gemini-runner.exe (the latest release, or $env:GEMINI_RUNNER_VERSION such as
#      'v0.6.0'), checks its SHA-256, puts it in %LOCALAPPDATA%\Programs\gemini-runner and adds
#      that folder to your user PATH.
#   2. Writes a suggested config.json if you don't already have one (never overwrites yours).
#   3. Installs or updates the Claude Code skill (~/.claude/skills/gemini-runner/SKILL.md) if
#      Claude Code is present (set $env:GEMINI_RUNNER_NO_SKILL = '1' to skip).
#
# Everything runs inside a script block, so nothing it sets stays in your PowerShell window.
& {
    $ErrorActionPreference = 'Stop'
    $repo = 'QueenRose4444/gemini-runner'
    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
    $asset = "gemini-runner-windows-$arch.zip"
    $dest = Join-Path $env:LOCALAPPDATA 'Programs\gemini-runner'
    $exe = Join-Path $dest 'gemini-runner.exe'

    # Windows PowerShell 5.1 may not offer TLS 1.2 by default
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor 3072

    # one tag for both downloads, so a release published in between can't mix them up
    $tag = $env:GEMINI_RUNNER_VERSION
    if (-not $tag) {
        $tag = (Invoke-RestMethod "https://api.github.com/repos/$repo/releases/latest" -UseBasicParsing).tag_name
        if (-not $tag) { throw 'Could not find the latest release on GitHub.' }
    }
    if (-not $tag.StartsWith('v')) { $tag = "v$tag" }
    $base = "https://github.com/$repo/releases/download/$tag"

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ('gemini-runner-' + [guid]::NewGuid())
    New-Item -ItemType Directory -Force -Path $tmp, $dest | Out-Null
    try {
        Write-Host "Downloading $asset ($tag) ..."
        Invoke-WebRequest "$base/$asset" -OutFile "$tmp\$asset" -UseBasicParsing
        Invoke-WebRequest "$base/SHA256SUMS.txt" -OutFile "$tmp\SHA256SUMS.txt" -UseBasicParsing

        $expected = (Get-Content "$tmp\SHA256SUMS.txt" | ForEach-Object {
                $parts = $_ -split '\s+'
                if ($parts.Length -ge 2 -and ($parts[1].TrimStart('*', '.', '/') -eq $asset)) { $parts[0] }
            } | Select-Object -First 1)
        if (-not $expected) { throw "Could not find the checksum for $asset in SHA256SUMS.txt" }
        $actual = (Get-FileHash "$tmp\$asset" -Algorithm SHA256).Hash
        if ($actual.ToLowerInvariant() -ne $expected.ToLowerInvariant()) {
            throw "Checksum mismatch for $asset (got $actual, expected $expected)"
        }
        Expand-Archive "$tmp\$asset" -DestinationPath $tmp -Force

        # A running gemini-runner.exe can't be overwritten but can be renamed: move it aside
        # first (as 'gemini-runner update' does), and put it back if the copy fails.
        $old = "$exe.old"
        if (Test-Path $old) { Remove-Item $old -Force -ErrorAction SilentlyContinue }
        $moved = $false
        if (Test-Path $exe) {
            Rename-Item $exe $old
            $moved = $true
        }
        try {
            Copy-Item "$tmp\gemini-runner.exe" $exe
        } catch {
            if ($moved) { Rename-Item $old $exe -ErrorAction SilentlyContinue }
            throw
        }
        if ($moved) { Remove-Item $old -Force -ErrorAction SilentlyContinue } # stays if it is running
    } finally {
        Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    # Add the folder to the user PATH. The value is read and written in the registry as it is
    # stored: %VARIABLE% entries stay unexpanded and the value keeps its type.
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    try {
        $raw = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
        if ($key.GetValueNames() -contains 'Path') { $kind = $key.GetValueKind('Path') }
        if ($kind -ne 'String' -and $kind -ne 'ExpandString') {
            throw "Your user PATH has registry type $kind; add $dest to it yourself."
        }
        $present = $raw -split ';' | Where-Object {
            $_ -and ([Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -ieq $dest.TrimEnd('\'))
        }
        if (-not $present) {
            $new = (@($raw.TrimEnd(';'), $dest) | Where-Object { $_ }) -join ';'
            $key.SetValue('Path', $new, $kind)
            # tell Explorer and new terminals that the environment changed (deleting a variable
            # that does not exist changes nothing but sends that notice)
            [Environment]::SetEnvironmentVariable('GEMINI_RUNNER_ENV_REFRESH', $null, 'User')
            $env:Path += ";$dest"
            Write-Host "Added $dest to your user PATH. Open a new terminal so other windows see it."
        }
    } finally {
        $key.Close()
    }

    # antivirus rules (SmartScreen, Defender attack surface reduction) may refuse a new,
    # unsigned exe: say so plainly instead of PowerShell's bare "Access is denied"
    $started = $true
    try { & $exe version } catch { $started = $false }
    if (-not $started -or $LASTEXITCODE -ne 0) {
        throw "Windows would not run $exe. Antivirus (SmartScreen or a Defender attack surface reduction rule) may be blocking new programs; allow that file or folder, then run: gemini-runner version"
    }
    Write-Host "Installed to $exe"

    # Write a suggested config.json only if you don't have one yet
    & $exe config init --if-missing
    if ($LASTEXITCODE -ne 0) { throw "gemini-runner config init failed (exit $LASTEXITCODE)" }

    # Install or refresh the Claude Code skill if Claude Code is present
    if ($env:GEMINI_RUNNER_NO_SKILL -ne '1') {
        $hasClaude = (Get-Command claude -ErrorAction SilentlyContinue) -or (Test-Path (Join-Path $HOME '.claude'))
        if ($hasClaude) {
            & $exe setup-claude
            if ($LASTEXITCODE -ne 0) { throw "gemini-runner setup-claude failed (exit $LASTEXITCODE)" }
        } else {
            Write-Host 'Tip: after installing Claude Code, run "gemini-runner setup-claude" to add the Claude Code skill.'
        }
    }

    Write-Host 'To update later, run: gemini-runner update'
}
