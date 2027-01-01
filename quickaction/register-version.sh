#!/bin/zsh
# register-version — take a file as the next version of a named series.
#
#   register-version.sh <file> <name> [--binder <binder>]
#   register-version.sh --list <name>
#
# Versions are a naming rule for handles, nothing register knows about: every
# version is a file with a record of its own and the handle `<name>:vN`, and
# the newest also has `<name>:latest`. A .ref placeholder that names only
# `<name>:latest` follows the series (see FILEREF.md).
#
# What it does for <file>:
#   1. finds the highest `<name>:vN` in the register (N from 1 to 99) and
#      takes N+1, or 1 for a new series,
#   2. gives the file the handle `<name>:vN`; a file without a record of its
#      own is added first, to <binder> or to no binder,
#   3. moves `<name>:latest` from the record that has it to this one.
#
# Refused: a file that already has a handle of this series, a folder, a name
# with a colon or a leading dash. Nothing is written before these checks.
#
# --list prints the versions of a series, one per line: handle, a mark for
# the one that is latest, and the path or "(file not found)".

set -u

ENV_FILE="$HOME/.config/fileregister/quickaction.env"
[[ -r "$ENV_FILE" ]] && source "$ENV_FILE"
[[ -n "${GRUBBER_SET:-}" ]]    && export GRUBBER_SET
[[ -n "${GRUBBER_NOTES:-}" ]]  && export GRUBBER_NOTES
[[ -n "${GRUBBER_CONFIG:-}" ]] && export GRUBBER_CONFIG
export PATH="$HOME/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
# An explicit REGISTER_BIN wins. Without one: ~/bin, then Homebrew, then PATH.
[ -n "${REGISTER_BIN:-}" ] || REGISTER_BIN=$(command -v register) || REGISTER_BIN="$HOME/bin/register"

die() { print -r -- "Error: $1" >&2; exit 1 }
usage() {
  print -r -- "usage: $0 <file> <name> [--binder <binder>]" >&2
  print -r -- "       $0 --list <name>" >&2
  exit 2
}

[[ -x "$REGISTER_BIN" ]] || die "register not found: $REGISTER_BIN"

check_name() {
  [[ -n "$1" && "$1" != -* && "$1" != *:* && "$1" != *[[:space:]]* ]] \
    || die "'$1' is no series name (no colon, no blank, no leading dash)."
}

# Only stdout is the path. The engine may write warnings to stderr.
resolve() { "$REGISTER_BIN" resolve "$1" 2>/dev/null }

# taken <handle>: a record has it, whether or not its file can be found.
taken() { "$REGISTER_BIN" resolve --record "$1" 2>/dev/null | grep -q '^id:' }

# own_id <file>: the id of the file's own record, empty when it has none.
own_id() {
  "$REGISTER_BIN" of "$1" 2>/dev/null | sed -n -E 's/^id:[[:space:]]*([0-9]+)$/\1/p' | head -n 1
}

# akas <id>: the record's handles, one per line.
akas() {
  "$REGISTER_BIN" resolve --record "$1" 2>/dev/null | sed -n -E 's/^aka:[[:space:]]*//p' | head -n 1 | tr ',' '\n' | sed -E 's/^[[:space:]]+//; s/[[:space:]]+$//' | grep -v '^$'
}

if [[ "${1:-}" == --list ]]; then
  [[ $# == 2 ]] || usage
  name="$2"; check_name "$name"
  latest=$(resolve "${name}:latest") || latest=""
  found=0
  for (( n = 1; n <= 99; n++ )); do
    p=$(resolve "${name}:v$n") || { taken "${name}:v$n" && p="(file not found)" } || continue
    mark=" "
    [[ -n "$latest" && "$p" == "$latest" ]] && mark="*"
    print -r -- "${(r:20:):-${name}:v$n} $mark $p"
    (( found++ ))
  done
  (( found > 0 )) || { print -r -- "No version of '$name'."; exit 1 }
  [[ -n "$latest" ]] || { taken "${name}:latest" && print -r -- "The file of ${name}:latest cannot be found." >&2 } \
    || print -r -- "No record has ${name}:latest." >&2
  exit 0
fi

(( $# >= 2 )) || usage
file="$1"; name="$2"; shift 2
binder=""
if (( $# > 0 )); then
  [[ "$1" == --binder && -n "${2:-}" && $# == 2 ]] || usage
  binder="$2"
fi
check_name "$name"
[[ -d "$file" ]] && die "${file:t} is a folder or a package."
[[ -f "$file" ]] || die "$file is not a file."

# The next number.
next=1
for (( n = 99; n >= 1; n-- )); do
  if taken "${name}:v$n"; then next=$(( n + 1 )); break; fi
done
(( next <= 99 )) || die "${name}:v99 exists; this script counts no further."
handle="${name}:v$next"

id=$(own_id "$file")
if [[ -n "$id" ]]; then
  for a in "${(@f)$(akas "$id")}"; do
    [[ "$a" == "$name":* ]] && die "${file:t} already has the handle $a."
  done
  out=$("$REGISTER_BIN" aka "$id" --add "$handle" 2>&1) || die "could not give ${file:t} the handle $handle. $out"
  how="handle added to its record $id"
else
  if [[ -n "$binder" ]]; then
    out=$("$REGISTER_BIN" add "$file" --binder "$binder" --aka "$handle" 2>&1)
  else
    out=$(REGISTER_BINDER= "$REGISTER_BIN" add "$file" --aka "$handle" 2>&1)
  fi || die "register add failed. $out"
  id=$(own_id "$file")
  [[ -n "$id" ]] || die "register add left ${file:t} without an id. $out"
  how="newly registered as $id"
fi

# Move :latest. Taken from the old record only once the new one has its
# version handle, and given back when the new one cannot take it.
had=""
if taken "${name}:latest"; then
  had=$("$REGISTER_BIN" resolve --record "${name}:latest" 2>/dev/null | sed -n -E 's/^id:[[:space:]]*([0-9]+)$/\1/p' | head -n 1)
  out=$("$REGISTER_BIN" aka "${name}:latest" --remove "${name}:latest" 2>&1) \
    || die "$handle is set, but ${name}:latest could not be taken from its record. $out"
fi
if ! out=$("$REGISTER_BIN" aka "$id" --add "${name}:latest" 2>&1); then
  [[ -n "$had" ]] && "$REGISTER_BIN" aka "$had" --add "${name}:latest" >/dev/null 2>&1
  die "$handle is set, but ${name}:latest could not be moved. $out"
fi

print -r -- "${file:t} is $handle and ${name}:latest ($how)."
