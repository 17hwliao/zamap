#!/usr/bin/env sh
set -eu
version=${1:-0.1.0-dev}
case "$version" in ''|*[!A-Za-z0-9._+-]*) printf '%s\n' 'Invalid version.' >&2; exit 2;; esac
if [ "$#" -gt 0 ]; then shift; fi
cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
export CGO_ENABLED=0
export GOMEMLIMIT=${GOMEMLIMIT:-3GiB}
mkdir -p dist
if [ "$#" -eq 0 ]; then set -- windows/amd64 windows/arm64 darwin/amd64 darwin/arm64 linux/amd64 linux/arm64; fi
checksums="dist/checksums.txt"
: > "$checksums"
hash_file() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print tolower($1)}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print tolower($1)}'
    else
        printf '%s\n' 'Neither sha256sum nor shasum found.' >&2
        exit 1
    fi
}
for target in "$@"; do
    case "$target" in windows/amd64|windows/arm64|darwin/amd64|darwin/arm64|linux/amd64|linux/arm64) ;; *) printf 'Unsupported target: %s\n' "$target" >&2; exit 2;; esac
    GOOS=${target%/*}; GOARCH=${target#*/}; export GOOS GOARCH
    extension=''; if [ "$GOOS" = windows ]; then extension='.exe'; fi
    filename="zamap-$GOOS-$GOARCH$extension"
    output="dist/$filename"
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$output" ./cmd/zamap
    digest=$(hash_file "$output")
    printf '%s  %s\n' "$digest" "$filename" >> "$checksums"
    printf 'Built %s (%s, CGO disabled)\n' "$output" "$version"
done
printf 'Wrote %s\n' "$checksums"
