#!/bin/bash
# Caido MCP Server & CLI Installer
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/c0tton-fluff/caido-mcp-server/main/install.sh | bash
#   curl -fsSL ... | TOOL=cli bash

set -euo pipefail

REPO="c0tton-fluff/caido-mcp-server"

download() {
    local url="$1"
    local dest="${2:-}"
    if command -v curl >/dev/null 2>&1; then
        if [ -n "$dest" ]; then
            curl -fsSL "$url" -o "$dest"
        else
            curl -fsSL "$url"
        fi
    elif command -v wget >/dev/null 2>&1; then
        if [ -n "$dest" ]; then
            wget -q "$url" -O "$dest"
        else
            wget -qO- "$url"
        fi
    else
        echo "Error: curl or wget required" >&2
        exit 1
    fi
}

# Fetch latest release version from GitHub API
if [ -n "${VERSION:-}" ]; then
    echo "Using specified version: $VERSION"
else
    VERSION=$(download "https://api.github.com/repos/${REPO}/releases/latest" | grep '"tag_name"' | cut -d'"' -f4 || true)
    if [ -z "$VERSION" ]; then
        echo "Error: could not determine latest version from GitHub" >&2
        exit 1
    fi
fi
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
TOOL="${TOOL:-mcp}"

case "$TOOL" in
    mcp|server) TOOL_NAME="caido-mcp-server" ;;
    cli)        TOOL_NAME="caido-cli" ;;
    *)          echo "Unknown TOOL: $TOOL (use 'mcp' or 'cli')" >&2; exit 1 ;;
esac

# Detect OS and architecture
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)

case "$OS" in
    darwin) OS="darwin" ;;
    linux) OS="linux" ;;
    mingw*|msys*|cygwin*) OS="windows" ;;
    *) echo "Unsupported OS: $OS" >&2; exit 1 ;;
esac

case "$ARCH" in
    x86_64|amd64) ARCH="amd64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

BINARY="${TOOL_NAME}-${OS}-${ARCH}"
TARGET_NAME="${TOOL_NAME}"
if [ "$OS" = "windows" ]; then
    BINARY="${BINARY}.exe"
    TARGET_NAME="${TOOL_NAME}.exe"
fi

BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
URL="${BASE_URL}/${BINARY}"
CHECKSUMS_URL="${BASE_URL}/sha256sums.txt"

echo "Installing ${TOOL_NAME} ${VERSION}..."
echo "  OS: ${OS}, Arch: ${ARCH}"
echo "  URL: ${URL}"

# Create install directory
mkdir -p "$INSTALL_DIR"

# Download into temp files in INSTALL_DIR so the final mv is atomic.
TMP_BIN=$(mktemp "${INSTALL_DIR}/.${TARGET_NAME}.XXXXXX")
TMP_SUMS=$(mktemp "${INSTALL_DIR}/.sha256sums.XXXXXX")
trap 'rm -f "${TMP_BIN:-}" "${TMP_SUMS:-}"' EXIT

download "$URL" "$TMP_BIN"
download "$CHECKSUMS_URL" "$TMP_SUMS"

# Verify SHA-256 checksum against sha256sums.txt from the same release.
EXPECTED_SHA=$(awk -v bin="$BINARY" '$2 == bin || $2 == "*"bin { print $1; exit }' "$TMP_SUMS")
if [ -z "$EXPECTED_SHA" ]; then
    echo "Error: checksum for ${BINARY} not found in sha256sums.txt" >&2
    exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL_SHA=$(sha256sum "$TMP_BIN" | awk '{ print $1 }')
elif command -v shasum >/dev/null 2>&1; then
    ACTUAL_SHA=$(shasum -a 256 "$TMP_BIN" | awk '{ print $1 }')
else
    echo "Error: sha256sum or shasum required to verify download" >&2
    exit 1
fi

if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
    echo "Error: SHA-256 checksum mismatch for ${BINARY}" >&2
    echo "  Expected: ${EXPECTED_SHA}" >&2
    echo "  Actual:   ${ACTUAL_SHA}" >&2
    exit 1
fi
echo "  Checksum: OK (${ACTUAL_SHA})"

chmod +x "$TMP_BIN"
mv -f "$TMP_BIN" "${INSTALL_DIR}/${TARGET_NAME}"

echo ""
echo "Installed to: ${INSTALL_DIR}/${TARGET_NAME}"
echo ""

if [ "$TOOL_NAME" = "caido-mcp-server" ]; then
    echo "Next steps:"
    echo "  1. Add ${INSTALL_DIR} to your PATH (if not already)"
    echo "  2. Run: CAIDO_URL=http://127.0.0.1:8080 caido-mcp-server login"
    echo "  3. Add to your MCP config (see README)"
else
    echo "Next steps:"
    echo "  1. Add ${INSTALL_DIR} to your PATH (if not already)"
    echo "  2. Authenticate: CAIDO_URL=http://127.0.0.1:8080 caido-mcp-server login"
    echo "     (or set CAIDO_ACCESS_TOKEN)"
    echo "  3. Run: caido-cli status -u http://127.0.0.1:8080"
fi
