#!/usr/bin/env bash
# Display agent9s version and update notification in tmux status bar

# The directory keeps the name from before the rename: the program writes there too.
VERSION_FILE="$HOME/.cache/claude-dashboard/version"
CURRENT_VERSION_FILE="$HOME/.cache/claude-dashboard/current-version"
LAST_CHECK_FILE="$HOME/.cache/claude-dashboard/last-check"

# Create cache directory if it doesn't exist
mkdir -p "$HOME/.cache/claude-dashboard"

# Replace a cache file, never empty it: another run may be reading it.
save() {
    echo "$1" > "$2.$$" && mv "$2.$$" "$2" || rm -f "$2.$$"
}

# Check for updates every hour
CURRENT_TIME=$(date +%s)
LAST_CHECK=0
if [ -f "$LAST_CHECK_FILE" ]; then
    LAST_CHECK=$(cat "$LAST_CHECK_FILE")
fi

# 3600 seconds = 1 hour
if [ $((CURRENT_TIME - LAST_CHECK)) -gt 3600 ]; then
    # Get current installed version
    COMMAND=$(command -v agent9s || command -v claude-dashboard)
    if [ -n "$COMMAND" ]; then
        CURRENT=$("$COMMAND" --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | sed 's/^/v/')
        if [ -n "$CURRENT" ]; then
            save "$CURRENT" "$CURRENT_VERSION_FILE"
        fi
    fi

    # Get latest version from GitHub (-L: the repository may have been renamed)
    LATEST=$(curl -sL https://api.github.com/repos/seunggabi/agent9s/releases/latest | grep -oE '"tag_name": "v[0-9]+\.[0-9]+\.[0-9]+"' | cut -d'"' -f4 || echo "")

    if [ -n "$LATEST" ]; then
        save "$LATEST" "$VERSION_FILE"
    fi

    save "$CURRENT_TIME" "$LAST_CHECK_FILE"
fi

# Read cached version info
CURRENT=""
LATEST=""
if [ -f "$CURRENT_VERSION_FILE" ]; then
    CURRENT=$(cat "$CURRENT_VERSION_FILE")
fi
if [ -f "$VERSION_FILE" ]; then
    LATEST=$(cat "$VERSION_FILE")
fi

if [ -z "$CURRENT" ]; then
    exit 0
fi

# Display version with update notification. Only a newer release counts: the
# latest tag is cached for an hour, so a fresh install can be ahead of it.
NEWEST=$(printf '%s\n%s\n' "$CURRENT" "$LATEST" | sort -V | tail -1)
if [ -n "$LATEST" ] && [ "$CURRENT" != "$LATEST" ] && [ "$NEWEST" = "$LATEST" ]; then
    echo "📦 $CURRENT → $LATEST"
else
    echo "✓ $CURRENT"
fi
