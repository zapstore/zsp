#!/bin/sh
# Usage: webapp-zsp.sh <version> <dist-dir> <webapp-zsp-ts>
# Updates ZSP_VERSION and binary hashes/sizes in webapp/lib/zsp.ts without
# committing. <version> has no leading v.
set -eu

version=$1
dist=$2
target=$3

[ -f "$target" ] || { echo "missing $target" >&2; exit 1; }

sha() {
	shasum -a 256 "$1" | cut -d' ' -f1
}

bytes() {
	wc -c < "$1" | tr -d ' \t\r\n'
}

group_digits() {
	awk -v n="$1" 'BEGIN {
		out = ""
		len = length(n)
		for (i = 1; i <= len; i++) {
			if (i > 1 && (len - i + 1) % 3 == 0) out = out "_"
			out = out substr(n, i, 1)
		}
		print out
	}'
}

for arch in darwin-arm64 linux-amd64 linux-arm64; do
	f="$dist/zsp-$version-$arch"
	[ -f "$f" ] || { echo "missing $f; run make release-assets" >&2; exit 1; }
done

darwin_sha=$(sha "$dist/zsp-$version-darwin-arm64")
darwin_size=$(group_digits "$(bytes "$dist/zsp-$version-darwin-arm64")")
amd64_sha=$(sha "$dist/zsp-$version-linux-amd64")
amd64_size=$(group_digits "$(bytes "$dist/zsp-$version-linux-amd64")")
arm64_sha=$(sha "$dist/zsp-$version-linux-arm64")
arm64_size=$(group_digits "$(bytes "$dist/zsp-$version-linux-arm64")")

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT

awk \
	-v ver="$version" \
	-v darwin_sha="$darwin_sha" -v darwin_size="$darwin_size" \
	-v amd64_sha="$amd64_sha" -v amd64_size="$amd64_size" \
	-v arm64_sha="$arm64_sha" -v arm64_size="$arm64_size" '
BEGIN {
	shas["darwin-arm64"] = darwin_sha
	sizes["darwin-arm64"] = darwin_size
	shas["linux-amd64"] = amd64_sha
	sizes["linux-amd64"] = amd64_size
	shas["linux-arm64"] = arm64_sha
	sizes["linux-arm64"] = arm64_size
	arch = ""
	ver_hits = 0
}
/^export const ZSP_VERSION = / {
	print "export const ZSP_VERSION = \x27" ver "\x27;"
	ver_hits++
	next
}
/file: \x27zsp-.*-(darwin-arm64|linux-amd64|linux-arm64)\x27,/ {
	match($0, /(darwin-arm64|linux-amd64|linux-arm64)/)
	arch = substr($0, RSTART, RLENGTH)
	match($0, /^[ \t]*/)
	indent = substr($0, RSTART, RLENGTH)
	print indent "file: \x27zsp-" ver "-" arch "\x27,"
	file_hits[arch]++
	next
}
arch != "" && /sha256: / {
	match($0, /^[ \t]*/)
	indent = substr($0, RSTART, RLENGTH)
	print indent "sha256: \x27" shas[arch] "\x27,"
	sha_hits[arch]++
	next
}
arch != "" && /size: / {
	match($0, /^[ \t]*/)
	indent = substr($0, RSTART, RLENGTH)
	print indent "size: " sizes[arch] ","
	size_hits[arch]++
	arch = ""
	next
}
{ print }
END {
	if (ver_hits != 1) {
		print "expected 1 ZSP_VERSION line, found " ver_hits > "/dev/stderr"
		exit 1
	}
	for (a in shas) {
		if (file_hits[a] != 1 || sha_hits[a] != 1 || size_hits[a] != 1) {
			print "failed to update target " a " in webapp zsp.ts" > "/dev/stderr"
			exit 1
		}
	}
}
' "$target" > "$tmp"

mv "$tmp" "$target"
echo "webapp: updated $target to $version (uncommitted)"
