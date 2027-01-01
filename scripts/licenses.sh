#!/bin/sh
# Collect the license texts of the binary's dependencies, Go itself and the CA bundle into $1.
set -eu
out=$1
mkdir -p "$out"
cp LICENSE "$out/patchmon-mcp-go.txt"
cp "$(go env GOROOT)/LICENSE" "$out/go.txt"
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/patchmon-mcp | sort -u |
  while read -r path dir; do
    [ -n "$path" ] || continue
    name=$(printf '%s' "$path" | tr / _)
    found=0
    for f in "$dir"/LICENSE* "$dir"/NOTICE*; do
      [ -f "$f" ] || continue
      cat "$f" >> "$out/$name.txt"
      found=1
    done
    [ "$found" = 1 ] || { echo "no license file in $path" >&2; exit 1; }
  done
cat > "$out/ca-certificates.txt" <<'EOF'
/etc/ssl/certs/ca-certificates.crt is the Mozilla CA certificate bundle as packaged by Alpine Linux.
License: Mozilla Public License 2.0, https://www.mozilla.org/MPL/2.0/
Source: https://gitlab.alpinelinux.org/alpine/ca-certificates
EOF
