#!/usr/bin/env bash

set -e

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Configuration
# GitHub redirects this address after the repository is renamed: curl needs -L.
REPO="seunggabi/agent9s"
DEFAULT_BINARY_NAME="agent9s"
# The name up to v0.27.1. Hooks, key bindings and status bars that exist call it.
OLD_BINARY_NAME="claude-dashboard"
INSTALL_DIR="$HOME/.local/bin"

# Helper function to run commands and exit on failure
ensure() {
    if ! "$@"; then
        echo -e "${RED}Error: Command failed: $*${NC}" >&2
        exit 1
    fi
}

# Print colored messages
print_info() {
    echo -e "${GREEN}$1${NC}"
}

print_warn() {
    echo -e "${YELLOW}$1${NC}"
}

print_error() {
    echo -e "${RED}$1${NC}"
}

# Setup shell and PATH
setup_shell_and_path() {
    print_info "Setting up shell configuration..."

    # Create .local/bin if it doesn't exist
    mkdir -p "$INSTALL_DIR"

    # $SHELL is the shell of the user. With "curl | bash" the one that runs this is always bash.
    local shell_config=""
    case "${SHELL##*/}" in
        zsh) shell_config="$HOME/.zshrc" ;;
        bash)
            if [ -f "$HOME/.bashrc" ] || [ ! -f "$HOME/.bash_profile" ]; then
                shell_config="$HOME/.bashrc"
            else
                shell_config="$HOME/.bash_profile"
            fi
            ;;
    esac

    # Add to PATH if not already there, as the whole path or as the line below
    case ":$PATH:" in
        *":$INSTALL_DIR:"*) ;;
        *)
            if [ -n "$shell_config" ] && grep -v '^[[:space:]]*#' "$shell_config" 2>/dev/null |
                grep -qF -e "$INSTALL_DIR" -e '$HOME/.local/bin'; then
                : # it is there, for the next terminal
            elif [ -n "$shell_config" ] && printf '\n# Added by agent9s installer\nexport PATH="$HOME/.local/bin:$PATH"\n' 2>/dev/null >> "$shell_config"; then
                print_info "Added $INSTALL_DIR to PATH in $shell_config"
            else
                print_warn "$INSTALL_DIR is not in PATH: add it in the configuration of your shell"
            fi
            ;;
    esac

    # Add to current session PATH
    export PATH="$INSTALL_DIR:$PATH"
}

# Detect platform and architecture
detect_platform_and_arch() {
    # Detect OS
    case "$(uname -s)" in
        Linux*)
            PLATFORM="linux"
            ;;
        Darwin*)
            PLATFORM="darwin"
            ;;
        *)
            print_error "Unsupported operating system: $(uname -s)"
            exit 1
            ;;
    esac

    # Detect architecture
    local machine_arch="$(uname -m)"
    case "$machine_arch" in
        x86_64|amd64)
            ARCHITECTURE="amd64"
            ;;
        arm64|aarch64)
            ARCHITECTURE="arm64"
            ;;
        *)
            print_error "Unsupported architecture: $machine_arch"
            exit 1
            ;;
    esac

    # Handle Rosetta on macOS
    if [ "$PLATFORM" = "darwin" ] && [ "$ARCHITECTURE" = "arm64" ]; then
        if [ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = "1" ]; then
            print_warn "Running under Rosetta, using amd64 binary"
            ARCHITECTURE="amd64"
        fi
    fi

    print_info "Detected platform: $PLATFORM $ARCHITECTURE"
}

# Get latest version from GitHub
get_latest_version() {
    print_info "Fetching latest version from GitHub..."

    local api_url="https://api.github.com/repos/$REPO/releases/latest"
    local version_json

    if command -v curl >/dev/null 2>&1; then
        version_json=$(curl -sL "$api_url")
    elif command -v wget >/dev/null 2>&1; then
        version_json=$(wget -qO- "$api_url")
    else
        print_error "Neither curl nor wget found. Please install one of them."
        exit 1
    fi

    # Extract version tag (remove 'v' prefix)
    VERSION=$(echo "$version_json" | grep '"tag_name"' | sed -E 's/.*"v?([^"]+)".*/\1/')

    if [ -z "$VERSION" ]; then
        print_error "Failed to fetch latest version"
        exit 1
    fi

    print_info "Latest version: $VERSION"
}

# Download release
download_release() {
    local download_url="$1"
    local output_file="$2"

    print_info "Downloading from $download_url..."

    if command -v curl >/dev/null 2>&1; then
        ensure curl -fsSL -o "$output_file" "$download_url"
    elif command -v wget >/dev/null 2>&1; then
        ensure wget -q -O "$output_file" "$download_url"
    else
        print_error "Neither curl nor wget found. Please install one of them."
        exit 1
    fi
}

# Extract and install
extract_and_install() {
    local archive_file="$1"
    local binary_name="$2"
    local temp_dir="$3"

    print_info "Extracting archive..."
    ensure tar -xzf "$archive_file" -C "$temp_dir"

    # Up to v0.27.1 the archive has the binary under the old name only
    local binary_path="$temp_dir/$DEFAULT_BINARY_NAME"
    if [ ! -f "$binary_path" ]; then
        binary_path="$temp_dir/$OLD_BINARY_NAME"
    fi

    if [ ! -f "$binary_path" ]; then
        print_error "Binary not found in archive"
        exit 1
    fi

    # Make executable
    ensure chmod +x "$binary_path"

    # Move to install directory
    local install_path="$INSTALL_DIR/$binary_name"
    print_info "Installing to $install_path..."
    ensure mv -f "$binary_path" "$install_path"

    # The old command stays, as a link that replaces an earlier binary in one step
    if [ "$binary_name" = "$DEFAULT_BINARY_NAME" ]; then
        ensure ln -s "$binary_name" "$temp_dir/link"
        ensure mv -f "$temp_dir/link" "$INSTALL_DIR/$OLD_BINARY_NAME"
    fi

    # Helper scripts are embedded in the binary and installed by
    # `agent9s setup` (run automatically on first launch).

    print_info "Installation complete!"
}

# Check if command exists
check_command_exists() {
    local cmd="$1"
    if command -v "$cmd" >/dev/null 2>&1; then
        local current_version
        current_version=$("$cmd" --version 2>/dev/null | head -n1 || echo "unknown")
        print_warn "$cmd is already installed: $current_version"
        print_info "This will upgrade/reinstall it."
        return 0
    fi
    return 1
}

# Check and install dependencies
check_and_install_dependencies() {
    print_info "Checking dependencies..."

    # Check for tmux
    if ! command -v tmux >/dev/null 2>&1; then
        print_warn "tmux is not installed"

        if [ "$PLATFORM" = "darwin" ]; then
            if command -v brew >/dev/null 2>&1; then
                print_info "Installing tmux via Homebrew..."
                ensure brew install tmux
            else
                print_error "Homebrew not found. Please install tmux manually:"
                print_error "  brew install tmux"
                exit 1
            fi
        elif [ "$PLATFORM" = "linux" ]; then
            if command -v apt-get >/dev/null 2>&1; then
                print_info "Installing tmux via apt-get..."
                ensure sudo apt-get update
                ensure sudo apt-get install -y tmux
            elif command -v yum >/dev/null 2>&1; then
                print_info "Installing tmux via yum..."
                ensure sudo yum install -y tmux
            elif command -v pacman >/dev/null 2>&1; then
                print_info "Installing tmux via pacman..."
                ensure sudo pacman -S --noconfirm tmux
            else
                print_error "Package manager not found. Please install tmux manually."
                exit 1
            fi
        fi
    else
        print_info "tmux is already installed"
    fi
}

# Run gh with a time limit (stock macOS has no `timeout`), never reading stdin.
# Combined stdout+stderr goes to GH_OUT; the return code is gh's own
# (124/143 on timeout).
gh_timed() {
    local f rc=0 pid wd
    f=$(mktemp 2>/dev/null) || return 1
    if command -v timeout >/dev/null 2>&1; then
        timeout 15 gh "$@" >"$f" 2>&1 </dev/null || rc=$?
    elif command -v gtimeout >/dev/null 2>&1; then
        gtimeout 15 gh "$@" >"$f" 2>&1 </dev/null || rc=$?
    else
        gh "$@" >"$f" 2>&1 </dev/null &
        pid=$!
        ( sleep 15; kill "$pid" ) >/dev/null 2>&1 &
        wd=$!
        { wait "$pid"; } 2>/dev/null || rc=$?
        kill "$wd" >/dev/null 2>&1 || true
        { wait "$wd"; } 2>/dev/null || true
    fi
    GH_OUT=$(cat "$f" 2>/dev/null) || GH_OUT=""
    rm -f "$f"
    return "$rc"
}

# One-time, opt-in offer to star the repo. Never fails the install.
# Silent when AGENT9S_NO_STAR (or CLAUDE_DASHBOARD_NO_STAR) or CI is set, when run as root, when
# already offered, or unless both input and output are a terminal. Bash only
# (the install itself also runs under plain sh). Never stars without an
# explicit "y".
offer_star() {
    local url="https://github.com/$REPO"
    local api="user/starred/$REPO"
    # In the directory that the program uses, see internal/brand
    local marker="${HOME:-}/.agent9s/star-offered"
    if [ -e "${HOME:-}/.claude-dashboard/star-offered" ] ||
        { [ ! -e "${HOME:-}/.agent9s" ] && [ -e "${HOME:-}/.claude-dashboard" ]; }; then
        marker="${HOME:-}/.claude-dashboard/star-offered"
    fi
    local from_tty=0 answer="" old_int=""

    [ -n "${BASH_VERSION:-}" ] || return 0
    [ -n "${AGENT9S_NO_STAR:-}${CLAUDE_DASHBOARD_NO_STAR:-}" ] && return 0
    [ -n "${CI:-}" ] && return 0
    [ -n "${HOME:-}" ] || return 0
    # As root (e.g. sudo) the marker and gh login would be root's, not the user's.
    [ "$(id -u 2>/dev/null)" = "0" ] && return 0
    [ -t 1 ] || return 0
    [ -e "$marker" ] && return 0

    # With `curl | bash`, stdin is the script, so ask on /dev/tty instead.
    if [ ! -t 0 ]; then
        { : </dev/tty; } 2>/dev/null || return 0
        from_tty=1
    fi

    # Record the offer first so re-running (upgrading) never asks twice.
    # If it cannot be recorded, stay quiet rather than risk nagging.
    mkdir -p "${marker%/*}" 2>/dev/null && : >"$marker" 2>/dev/null || return 0

    if ! command -v gh >/dev/null 2>&1; then
        echo ""
        print_info "If agent9s is useful, a star helps: $url"
        return 0
    fi

    local rc=0
    gh_timed api --hostname github.com "$api" || rc=$?
    if [ "$rc" -eq 0 ]; then
        return 0 # already starred
    fi
    case "$GH_OUT" in
        *"HTTP 404"*) ;;
        *)
            echo ""
            print_info "If agent9s is useful, a star helps: $url"
            return 0
            ;;
    esac

    # Ctrl-C at the prompt means no, not a failed install. The read runs in a
    # subshell, which dies on SIGINT (bash 3.2 would not interrupt a trapped
    # read); the parent only needs a handler so it survives. No answer within
    # STAR_READ_TIMEOUT seconds (default 30) means no.
    old_int=$(trap -p INT)
    trap : INT
    if [ "$from_tty" -eq 1 ]; then
        printf '\n%b' "${GREEN}Star $REPO on GitHub? [y/N] ${NC}" >/dev/tty
        answer=$(read -r -t "${STAR_READ_TIMEOUT:-30}" reply </dev/tty && printf '%s' "$reply") || answer=""
        echo "" >/dev/tty
    else
        printf '\n%b' "${GREEN}Star $REPO on GitHub? [y/N] ${NC}"
        answer=$(read -r -t "${STAR_READ_TIMEOUT:-30}" reply && printf '%s' "$reply") || answer=""
        echo ""
    fi
    if [ -n "$old_int" ]; then eval "$old_int"; else trap - INT; fi

    case "$answer" in
        y*|Y*)
            rc=0
            gh_timed api --hostname github.com -X PUT "$api" || rc=$?
            if [ "$rc" -eq 0 ]; then
                print_info "Thank you for the star!"
            else
                print_info "Could not star it. If agent9s is useful, a star helps: $url"
            fi
            ;;
    esac
    return 0
}

# Main installation flow
main() {
    local binary_name="$DEFAULT_BINARY_NAME"

    # Parse arguments
    while [ $# -gt 0 ]; do
        case "$1" in
            --name)
                binary_name="$2"
                shift 2
                ;;
            *)
                print_error "Unknown option: $1"
                echo "Usage: $0 [--name BINARY_NAME]"
                exit 1
                ;;
        esac
    done

    print_info "Installing agent9s as '$binary_name'..."

    # Check if already installed
    check_command_exists "$binary_name" || true

    # Detect platform and architecture
    detect_platform_and_arch

    # Check and install dependencies
    check_and_install_dependencies

    # Setup shell and PATH
    setup_shell_and_path

    # Get version (from env or fetch latest)
    if [ -z "$VERSION" ]; then
        get_latest_version
    else
        print_info "Using version from environment: $VERSION"
    fi

    # Build download URL. The archives keep the old name, which older copies of this script ask for.
    local archive_name="claude-dashboard_${VERSION}_${PLATFORM}_${ARCHITECTURE}.tar.gz"
    local download_url="https://github.com/$REPO/releases/download/v${VERSION}/${archive_name}"

    # Create temporary directory
    local temp_dir
    temp_dir=$(mktemp -d)
    trap 'rm -rf "$temp_dir"' EXIT

    local archive_file="$temp_dir/$archive_name"

    # Download release
    download_release "$download_url" "$archive_file"

    # Extract and install
    extract_and_install "$archive_file" "$binary_name" "$temp_dir"

    # Success message
    echo ""
    print_info "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    print_info "  agent9s v${VERSION} installed successfully!"
    print_info "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    echo ""
    print_info "Command: $binary_name"
    print_info "Location: $INSTALL_DIR/$binary_name"
    if [ "$binary_name" = "$DEFAULT_BINARY_NAME" ]; then
        print_info "The old command $OLD_BINARY_NAME works too."
    fi
    echo ""
    print_info "To start using it, either:"
    print_info "  1. Restart your terminal, or"
    print_info "  2. Run: export PATH=\"$INSTALL_DIR:\$PATH\""
    echo ""
    print_info "Then run: $binary_name"
    echo ""

    offer_star || true
}

# Tests set CLAUDE_DASHBOARD_INSTALL_SOURCED=1 and source this file to call
# the functions alone.
[ -n "${CLAUDE_DASHBOARD_INSTALL_SOURCED:-}" ] || main "$@"
