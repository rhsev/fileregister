# pins.sh — the pinned versions and checksums, for the scripts here.
# Sourced from the repository's root, not run.
#
# The Makefile holds the versions of fileanchor and grubber, the commit the
# fileanchor tag names and the SHA-256 of each release binary. The scripts
# read them from there, so a version is bumped in one place and a script
# cannot fetch something the Makefile would refuse.

# pin NAME prints what the Makefile holds for NAME. A variable of that name in
# the environment wins, as it does in make.
pin() {
	make -s --no-print-directory "pin-$1"
}

# fetch_checked URL FILE SHA256 downloads URL and puts it at FILE when its sum
# is the one given. Anything else is removed, and the script stops.
fetch_checked() {
	[ -n "$3" ] || {
		echo "no SHA-256 known for $1; set it in the Makefile next to the version" >&2
		exit 1
	}
	curl -fsSL -o "$2.part" "$1"
	got="$(shasum -a 256 "$2.part" | cut -d' ' -f1)"
	[ "$got" = "$3" ] || {
		rm -f "$2.part"
		echo "$1: SHA-256 is $got, not $3" >&2
		exit 1
	}
	mv "$2.part" "$2"
}

# clone_checked REPO TAG COMMIT DIR clones the tag and stops when it names
# another commit.
clone_checked() {
	git clone --depth 1 --branch "$2" "$1" "$4"
	got="$(git -C "$4" rev-parse HEAD)"
	[ "$got" = "$3" ] || {
		echo "$1 $2 is commit $got, not $3" >&2
		exit 1
	}
}
