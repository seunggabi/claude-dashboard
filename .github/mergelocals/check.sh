#!/bin/sh
# Usage: check.sh BINARY
# Builds the program of golang/go#84367 with the -gcflags that BINARY was built with
# and runs it. It fails when the flag against that bug is missing, for as long as the
# Go version in use has the bug.
set -eu
info=$(go version -m "$1")
flags=$(printf '%s\n' "$info" | sed -n 's/^[[:space:]]*build[[:space:]]*-gcflags=//p')
cd "$(dirname "$0")"
# Not the flags or the system of the build that calls this.
unset GOOS GOARCH GOAMD64 GOARM64
if ! GOFLAGS='' go run "-gcflags=$flags" .; then
	echo "$1 was built with -gcflags='$flags', see GOFLAGS in the Makefile" >&2
	exit 1
fi
