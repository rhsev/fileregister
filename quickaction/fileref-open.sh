#!/bin/sh
# fileref-open: open the original a .ref placeholder points to.
#
# A .ref is a Markdown file whose frontmatter names a fileregister record:
#
#   ---
#   type: fileref
#   id: "482910337"
#   aka: "model-north:v2"
#   filename: "Model North.xlsx"
#   ---
#   free text
#
# With an `id` the id decides and `aka` is a label for the reader. Without an
# `id` the `aka` decides, so a placeholder that names only a handle follows
# that handle when it moves to another record. `register resolve` turns the
# key into the path the original has now, and `open` hands that to its usual
# program. Only the frontmatter is read.
#
# Fallback: a placeholder that follows `<name>:latest` while no record has
# that handle opens the highest `<name>:vN` (N from 1 to 99) and says so.
#
# Every placeholder is an argument of its own. An app that calls this script
# has a bare PATH and none of the shell's variables, so the notes folder and,
# if set, the register binary come from
# ~/.config/fileregister/quickaction.env, the file the Quick Actions read.
#
# Headless mode (tests): FILEREF_HEADLESS=1 prints the resolved path instead
# of opening it, and writes errors to stderr instead of showing a dialog.

ENV_FILE="$HOME/.config/fileregister/quickaction.env"
[ -r "$ENV_FILE" ] && . "$ENV_FILE"
[ -n "${GRUBBER_SET:-}" ]    && export GRUBBER_SET
[ -n "${GRUBBER_NOTES:-}" ]  && export GRUBBER_NOTES
[ -n "${GRUBBER_CONFIG:-}" ] && export GRUBBER_CONFIG
export PATH="$HOME/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
# An explicit REGISTER_BIN wins. Without one: ~/bin, then Homebrew, then PATH.
[ -n "${REGISTER_BIN:-}" ] || REGISTER_BIN=$(command -v register) || REGISTER_BIN="$HOME/bin/register"

fail() {
    if [ -n "${FILEREF_HEADLESS:-}" ]; then
        printf 'Error: %s\n' "$1" >&2
    else
        osascript -e 'on run argv' \
                  -e 'display dialog (item 1 of argv) with title "fileref" buttons {"OK"} default button 1 with icon caution' \
                  -e 'end run' -- "$1" >/dev/null 2>&1
    fi
    status=1
}

# field <key> <file>: the value of `key:` in the frontmatter (the lines
# between a first line `---` and the next `---`), without surrounding blanks
# and YAML quotes. Empty when the file has no frontmatter or no such key.
field() {
    awk -v k="$1" '
        { sub(/\r$/, "") }
        NR == 1 { if ($0 != "---") exit; next }
        $0 == "---" { exit }
        index($0, k ":") == 1 { print substr($0, length(k) + 2); exit }
    ' "$2" | sed -E -e 's/^[[:space:]]+//; s/[[:space:]]+$//' \
        -e '/^".*"$/{ s/^"(.*)"$/\1/; s/\\(["\\])/\1/g; b' -e '}' \
        -e "/^'.*'\$/{ s/^'(.*)'\$/\\1/; s/''/'/g; }"
}

# say <text>: a remark that does not stop anything.
say() {
    if [ -n "${FILEREF_HEADLESS:-}" ]; then
        printf 'Note: %s\n' "$1" >&2
    else
        osascript -e 'on run argv' \
                  -e 'display notification (item 1 of argv) with title "fileref"' \
                  -e 'end run' -- "$1" >/dev/null 2>&1
    fi
}

# known <key>: a record has this key, whether or not its file can be found.
known() {
    "$REGISTER_BIN" resolve --record "$1" 2>/dev/null | grep -q '^id:'
}

# highest <name>: sets `path` and `version` to the highest <name>:vN that
# resolves, N from 99 down to 1. Fails when there is none.
highest() {
    version=99
    while [ "$version" -ge 1 ]; do
        path=$("$REGISTER_BIN" resolve "$1:v$version" 2>/dev/null) && return 0
        version=$((version - 1))
    done
    return 1
}

status=0
[ -x "$REGISTER_BIN" ] || { fail "register not found: $REGISTER_BIN"; exit 1; }

for ref in "$@"; do
    name=$(basename "$ref")
    [ -f "$ref" ] || { fail "$name: not a file."; continue; }

    [ "$(field type "$ref")" = fileref ] || {
        fail "$name: no frontmatter with 'type: fileref'."
        continue
    }

    id=$(field id "$ref")
    aka=$(field aka "$ref")
    if [ -n "$id" ]; then
        case "$id" in
            *[!0-9]*) fail "$name: the id is not a number (found: '$id')."; continue ;;
        esac
        key=$id
    elif [ -n "$aka" ]; then
        case "$aka" in
            -*) fail "$name: no usable aka (found: '$aka')."; continue ;;
        esac
        key=$aka
    else
        fail "$name: neither id nor aka."
        continue
    fi

    # Only stdout is the path. The engine may write warnings to stderr.
    path=$("$REGISTER_BIN" resolve "$key" 2>/dev/null) || {
        # The fallback is for a handle no record has. A record whose file is
        # gone is an error, not a reason to open an older version.
        fallback=""
        case "$id:$key" in
            :*:latest) known "$key" || fallback=1 ;;
        esac
        case "$fallback" in
            1)
                if highest "${key%:latest}"; then
                    say "$name: no record has $key. Opening ${key%:latest}:v$version instead."
                else
                    fail "$name: no record has $key, and there is no ${key%:latest}:vN to fall back on."
                    continue
                fi ;;
            *)
                why=$("$REGISTER_BIN" resolve "$key" 2>&1 >/dev/null)
                fail "$name: the original ($key) cannot be found. $why"
                continue ;;
        esac
    }
    [ -f "$path" ] || { fail "$name: the original is not a file: $path"; continue; }
    # A placeholder never points to a placeholder; opening one would loop.
    case "$path" in
        *.ref) fail "$name: the original is itself a fileref: $path"; continue ;;
    esac

    if [ -n "${FILEREF_HEADLESS:-}" ]; then
        printf '%s\n' "$path"
    else
        open "$path" || fail "$name: could not open $path"
    fi
done
exit $status
