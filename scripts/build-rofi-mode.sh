#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
output=${1:-build/lib/tmux-agent-launcher/remote-path.so}
mkdir -p -- "$(dirname -- "$output")"
stage=$(mktemp -- "$(dirname -- "$output")/.remote-path.XXXXXXXX")
trap 'rm -f -- "$stage"' EXIT
cc -std=c11 -O2 -fPIC -shared -Wall -Wextra -Werror $(pkg-config --cflags rofi gio-2.0) \
    rofi/remote-path.c -o "$stage" $(pkg-config --libs gio-2.0)
chmod 755 "$stage"
mv -fT -- "$stage" "$output"
