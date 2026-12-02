#!/bin/sh
# Installs (or updates) the latest gemini-runner release into ~/.local/bin (or $INSTALL_DIR).
#   curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | sh
#
# What it does:
#   1. Downloads gemini-runner and verifies its SHA-256 checksum.
#   2. Writes a suggested config.json if you don't already have one (never overwrites your custom config).
#   3. Installs/updates the Claude Code skill (~/.claude/skills/gemini-runner/SKILL.md) if Claude Code
#      is present (set GEMINI_RUNNER_NO_SKILL=1 to skip).
set -eu
repo="QueenRose4444/gemini-runner"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  *) echo "Unsupported OS: $os. On Windows use install.ps1; otherwise use go install." >&2; exit 1 ;;
esac
arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "Unsupported CPU: $arch. Use go install instead." >&2; exit 1 ;;
esac

asset="gemini-runner-$os-$arch.tar.gz"
dir="${INSTALL_DIR:-$HOME/.local/bin}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ..."
curl -fsSL "https://github.com/$repo/releases/latest/download/$asset" -o "$tmp/$asset"
curl -fsSL "https://github.com/$repo/releases/latest/download/SHA256SUMS.txt" -o "$tmp/SHA256SUMS.txt"

expected=$(awk -v f="$asset" '{ name=$2; sub(/^[*]?(\.\/)?/, "", name); if (name == f) { print $1; exit } }' "$tmp/SHA256SUMS.txt")
if [ -z "$expected" ]; then
  echo "Could not find checksum for $asset in SHA256SUMS.txt" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$asset" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')
else
  echo "Neither sha256sum nor shasum found; cannot verify download." >&2
  exit 1
fi
if [ "$actual" != "$expected" ]; then
  echo "Checksum mismatch for $asset (got $actual, expected $expected)" >&2
  exit 1
fi

tar -xzf "$tmp/$asset" -C "$tmp"
mkdir -p "$dir"
cp "$tmp/gemini-runner" "$dir/gemini-runner"
chmod 755 "$dir/gemini-runner"

"$dir/gemini-runner" version
echo "Installed to $dir/gemini-runner"
case ":$PATH:" in
  *":$dir:"*) ;;
  *) echo "Note: $dir is not on your PATH. Add it, for example:"
     echo "  echo 'export PATH=\"$dir:\$PATH\"' >> ~/.profile && . ~/.profile" ;;
esac

# Write a suggested config.json only if the user doesn't have one yet
"$dir/gemini-runner" config init --if-missing

# Install or refresh the Claude Code skill if Claude Code is present
if [ "${GEMINI_RUNNER_NO_SKILL:-0}" != "1" ]; then
  if command -v claude >/dev/null 2>&1 || [ -d "$HOME/.claude" ]; then
    "$dir/gemini-runner" setup-claude
  else
    echo 'Tip: after installing Claude Code, run "gemini-runner setup-claude" to add the Claude Code skill.'
  fi
fi

echo "To update later, run: gemini-runner update"
