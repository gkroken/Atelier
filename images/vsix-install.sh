#!/bin/sh
# vsix-install FILE NAME: unpack a VS Code extension package (.vsix) into code-server's
# built-in extensions as NAME (publisher.name). Built-in extensions load from there by
# directory scan, for every user, from the image: nothing is written into home
# folders, and users can't uninstall them by mistake. Needs unzip.
set -eu
[ $# -eq 2 ] || { echo "usage: vsix-install FILE NAME" >&2; exit 2; }
case $2 in *[!A-Za-z0-9._-]*|""|.*) echo "vsix-install: bad name \"$2\"" >&2; exit 2 ;; esac
dir=/usr/lib/code-server/lib/vscode/extensions/$2
tmp=$(mktemp -d)
unzip -q "$1" 'extension/*' -d "$tmp"
[ -f "$tmp/extension/package.json" ] || { echo "vsix-install: $1 has no extension/package.json" >&2; exit 1; }
mkdir -p "$dir"
cp -R "$tmp/extension/." "$dir"/
rm -rf "$tmp"
