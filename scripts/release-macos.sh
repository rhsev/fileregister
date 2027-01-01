#!/bin/sh
# release-macos.sh — build the downloadable macOS (Apple Silicon / arm64) bundle.
#
# Produces .build/dist/fileregister-macos-arm64.tar.gz: `register` (Go) plus the
# `fileanchor` engine (Swift) in the layout register expects (libexec/fileanchor),
# ready to attach to a GitHub release.
#
# With IDENTITY and NOTARY_PROFILE set, the programs in the bundle are signed
# with a Developer ID and notarized by Apple before they are packed, and they
# start after a browser download. Without them the bundle is not signed, and its
# INSTALL.txt says how to clear the quarantine flag. Both belong to whoever
# publishes:
#   IDENTITY="Developer ID Application: ..." NOTARY_PROFILE=name scripts/release-macos.sh
# A bare binary cannot carry a stapled ticket; macOS looks it up online.
#
# arm64 only: a universal / x86_64 bundle needs `fileanchor` built for x86_64,
# and the multi-arch `swift build --arch arm64 --arch x86_64` uses xcbuild, which
# requires FULL Xcode. With only the Command Line Tools we build the host arch.
# register itself (pure Go) cross-compiles freely; fileanchor is the constraint.
#
# The engine's source and grubber's binary are the ones the Makefile pins: the
# clone is checked against its commit, the download against its SHA-256.
#
# Env: FILEANCHOR_SRC (local checkout, used instead of the clone);
#      FILEANCHOR_VERSION with FILEANCHOR_COMMIT, GRUBBER_VERSION with
#      GRUBBER_SHA256_macos_arm64 (another tag and what it names);
#      IDENTITY with NOTARY_PROFILE (sign and notarize)
set -eu
cd "$(dirname "$0")/.."

IDENTITY="${IDENTITY:-}"
NOTARY_PROFILE="${NOTARY_PROFILE:-}"
if [ -n "$IDENTITY$NOTARY_PROFILE" ] && { [ -z "$IDENTITY" ] || [ -z "$NOTARY_PROFILE" ]; }; then
	echo "release-macos.sh: set both IDENTITY and NOTARY_PROFILE, or neither" >&2
	exit 1
fi

# The versions are the Makefile's, which are the ones the README says register
# is tested against. The bundle carries the engine, so a stale one ships an
# engine that cannot do what register expects of it — audit withholds its dead
# verdict then, which is correct but a poor thing to publish.
. scripts/pins.sh
FILEANCHOR_VERSION="$(pin FILEANCHOR_VERSION)"
FILEANCHOR_REPO="$(pin FILEANCHOR_REPO)"
# register album reads the Markdown layer through grubber, so the bundle carries
# it the way it carries the engine: the published release binary rather than a
# source build, for the same reason.
GRUBBER_VERSION="$(pin GRUBBER_VERSION)"
ARCH="arm64"
OUT="$(pwd)/.build/dist"
STAGE="$OUT/fileregister-macos-$ARCH"
# The version comes from the tag, as in the Makefile: what --version prints is
# what was tagged, or visibly not (1.4.0-2-g1a2b3c4-dirty).
VERSION="$(git describe --tags --dirty --always | sed 's/^v//')"
# A release without a version is worse than no release: stop, before the
# previous bundle is cleared, rather than ship a binary whose --version is empty.
[ -n "$VERSION" ] || { echo "release-macos.sh: no version from git describe — run it in a checkout" >&2; exit 1; }
rm -rf "$OUT"
mkdir -p "$STAGE/libexec"

echo "==> register $VERSION (Go, $ARCH)"
CGO_ENABLED=0 GOOS=darwin GOARCH="$ARCH" go build -ldflags="-X main.registerVersion=$VERSION" -o "$STAGE/register" ./cmd/register

echo "==> fileanchor (Swift, $ARCH) @ $FILEANCHOR_VERSION"
if [ -n "${FILEANCHOR_SRC:-}" ]; then
	SRC="$FILEANCHOR_SRC"
	echo "    (local checkout: $SRC)"
else
	SRC="$OUT/fileanchor-src"
	clone_checked "$FILEANCHOR_REPO" "$FILEANCHOR_VERSION" "$(pin FILEANCHOR_COMMIT)" "$SRC"
fi
( cd "$SRC" && swift build -c release )
ENGINE="$(find "$SRC/.build" -type f -name fileanchor -perm -111 | head -1)"
[ -n "$ENGINE" ] || { echo "error: built fileanchor binary not found" >&2; exit 1; }
cp "$ENGINE" "$STAGE/libexec/fileanchor"

echo "==> grubber @ $GRUBBER_VERSION (published release binary)"
fetch_checked "https://github.com/rhsev/grubber/releases/download/$GRUBBER_VERSION/grubber-macos-$ARCH" \
	"$STAGE/libexec/grubber" "$(pin "GRUBBER_SHA256_macos_$ARCH")"
chmod 755 "$STAGE/libexec/grubber"

# Three components, two licences: register and the engine are PolyForm
# Noncommercial, grubber is MIT — and MIT asks for its notice to travel with
# every copy. Each component's own file, so it is plain which applies to what.
mkdir -p "$STAGE/licenses"
cp LICENSE "$STAGE/licenses/fileregister.txt"
cp "$SRC/LICENSE" "$STAGE/licenses/fileanchor.txt"
fetch_checked "https://raw.githubusercontent.com/rhsev/grubber/$GRUBBER_VERSION/LICENSE" \
	"$STAGE/licenses/grubber.txt" "$(pin GRUBBER_LICENSE_SHA256)"

# grubber keeps the signature of its own release when that one is notarized.
if [ -n "$IDENTITY" ]; then
	echo "==> sign and notarize"
	sign() { # <binary> <identifier>
		codesign --force --options runtime --timestamp --identifier "$2" --sign "$IDENTITY" "$1"
		codesign --verify --strict "$1"
	}
	sign "$STAGE/register" com.rhsev.register
	sign "$STAGE/libexec/fileanchor" com.rhsev.fileanchor
	codesign --verify --strict -R=notarized --check-notarization "$STAGE/libexec/grubber" 2>/dev/null ||
		sign "$STAGE/libexec/grubber" com.rhsev.grubber
	zip -qj "$OUT/notarize.zip" "$STAGE/register" "$STAGE/libexec/fileanchor" "$STAGE/libexec/grubber"
	xcrun notarytool submit "$OUT/notarize.zip" --keychain-profile "$NOTARY_PROFILE" --wait \
		>"$OUT/notarize.log" 2>&1 || true
	cat "$OUT/notarize.log"
	grep -q "status: Accepted" "$OUT/notarize.log" || { echo "release-macos.sh: not notarized" >&2; exit 1; }
	rm -f "$OUT/notarize.zip" "$OUT/notarize.log"
fi

# Ask each binary in the bundle for its version before packing it: a bundle
# whose parts do not say what was pinned is not shipped.
check_version() { # <binary> <expected first line>
	got="$("$1" --version 2>&1 | head -1)"
	[ "$got" = "$2" ] || { echo "release-macos.sh: $(basename "$1") reports '$got', expected '$2'" >&2; exit 1; }
	echo "    $got"
}
echo "==> versions"
check_version "$STAGE/register" "register $VERSION"
check_version "$STAGE/libexec/fileanchor" "fileanchor $FILEANCHOR_VERSION"
check_version "$STAGE/libexec/grubber" "grubber ${GRUBBER_VERSION#v} (Go)"

{
cat <<'NOTE'
fileregister for macOS, Apple Silicon (arm64)

Contents
  register            the CLI
  libexec/fileanchor  the metadata engine register calls at runtime
  libexec/grubber     reads the Markdown layer (the notes and their blocks)
  licenses/           register and fileanchor: PolyForm Noncommercial 1.0.0;
                      grubber: MIT

Install (copy all three, keeping the libexec/ layout, onto your PATH):
  mkdir -p ~/bin/libexec
  cp register ~/bin/register
  cp libexec/fileanchor libexec/grubber ~/bin/libexec/

register finds each helper via its variable ($FILEANCHOR, $GRUBBER_BIN), then
on PATH, then in <dir-of-register>/libexec/, so the layout above works as is.
Without grubber, register manages only the index. The core commands run, but
the commands that read notes do not: album, order, annotate, aka, rename,
forget, marshal, reindex, cleanup and list --inbox/--curated.

NOTE
if [ -n "$IDENTITY" ]; then
	cat <<'NOTE'
The three programs are signed with a Developer ID and notarized by Apple. They
start after a browser download as well. On the first start macOS checks the
notarization online.
NOTE
else
	cat <<'NOTE'
Gatekeeper: these are command-line tools, not apps. Fetched with curl/wget they
run straight away. If you downloaded through a browser and macOS says the
developer cannot be verified, clear the quarantine flag once:
  xattr -dr com.apple.quarantine register libexec
NOTE
fi
cat <<'NOTE'

Point register at a notes directory first: export GRUBBER_NOTES=~/notes (README).

Upgrading from 2.0: the bookmark store moved. Once, before the first run:
  mkdir -p ~/.local/share/fileregister && mv ~/.local/share/bookmarks.json ~/.local/share/fileregister/
Intel Mac? Build from source instead (go install + `make fileanchor` +
`make grubber`).
Tested with fileanchor 1.6.0 and grubber v0.22.1.
NOTE
} > "$STAGE/INSTALL.txt"

TARBALL="$OUT/fileregister-macos-$ARCH.tar.gz"
tar -C "$OUT" -czf "$TARBALL" "fileregister-macos-$ARCH"
echo "==> $TARBALL"
shasum -a 256 "$TARBALL"
file "$STAGE/register" "$STAGE/libexec/fileanchor" "$STAGE/libexec/grubber"
