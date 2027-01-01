#!/bin/zsh
# register-fileref-check — on request: does the original still have the
# content it had when its .ref placeholder was made?
#
#   register-fileref-check.sh <placeholder>...     the given placeholders
#   register-fileref-check.sh --folder <dir>       every placeholder below a folder
#   register-fileref-check.sh --binder <name>      every placeholder added to a binder
#
# One line per placeholder:
#   unchanged     the original's sha256 is the one in the placeholder
#   changed       it differs
#   follows       a moving placeholder (no id, no sha256): nothing to compare
#   fallback      a moving placeholder whose <name>:latest no record has; the
#                 opener would take the highest <name>:vN, which is shown
#   mismatch      a fixed placeholder whose aka now names another file than
#                 its id; the opener takes the id
#   no sha256     a fixed placeholder that records none
#   unreachable   the original cannot be found (register resolve failed)
#   invalid       no frontmatter with `type: fileref` and an id or aka
#
# Reads every original once in full. Writes nothing. Exits 1 unless every
# placeholder is unchanged or follows.

set -u

ENV_FILE="$HOME/.config/fileregister/quickaction.env"
[[ -r "$ENV_FILE" ]] && source "$ENV_FILE"
[[ -n "${GRUBBER_SET:-}" ]]    && export GRUBBER_SET
[[ -n "${GRUBBER_NOTES:-}" ]]  && export GRUBBER_NOTES
[[ -n "${GRUBBER_CONFIG:-}" ]] && export GRUBBER_CONFIG
export PATH="$HOME/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
# An explicit REGISTER_BIN wins. Without one: ~/bin, then Homebrew, then PATH.
[ -n "${REGISTER_BIN:-}" ] || REGISTER_BIN=$(command -v register) || REGISTER_BIN="$HOME/bin/register"

[[ -x "$REGISTER_BIN" ]] || { print -r -- "register not found: $REGISTER_BIN" >&2; exit 2 }

# field <key> <file>: the value of `key:` in the frontmatter, without
# surrounding blanks and YAML quotes. As in fileref-open.sh.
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

# highest <name>: sets `orig` and `version` to the highest <name>:vN that
# resolves, N from 99 down to 1. As in fileref-open.sh.
highest() {
  for (( version = 99; version >= 1; version-- )); do
    orig=$("$REGISTER_BIN" resolve "$1:v$version" 2>/dev/null) && return 0
  done
  return 1
}

refs=()
if [[ "${1:-}" == --binder ]]; then
  [[ -n "${2:-}" ]] || { print -r -- "usage: $0 --binder <name>" >&2; exit 2 }
  paths=$("$REGISTER_BIN" list "$2" --paths 2>/dev/null) || { "$REGISTER_BIN" list "$2" --paths >/dev/null; exit 2 }
  refs=("${(@f)paths}")
  refs=(${(M)refs:#*.ref})
  (( ${#refs} > 0 )) || { print -r -- "No placeholder in binder '$2'."; exit 0 }
elif [[ "${1:-}" == --folder ]]; then
  [[ -d "${2:-}" ]] || { print -r -- "usage: $0 --folder <dir>" >&2; exit 2 }
  refs=("${(@f)$(find "$2" -type f -name '*.ref' 2>/dev/null | sort)}")
  refs=(${refs:#})
  (( ${#refs} > 0 )) || { print -r -- "No placeholder below $2."; exit 0 }
else
  refs=("$@")
  (( ${#refs} > 0 )) || { print -r -- "usage: $0 <placeholder>... | --folder <dir> | --binder <name>" >&2; exit 2 }
fi

rc=0
for ref in $refs; do
  verdict=""
  detail=""
  if [[ ! -f "$ref" || "$(field type "$ref")" != fileref ]]; then
    verdict=invalid
  else
    # As in fileref-open.sh: the id decides, an aka only without an id.
    key=$(field id "$ref")
    moving=""
    [[ -n "$key" ]] || { key=$(field aka "$ref"); moving=1 }
    want=$(field sha256 "$ref")
    if [[ -z "$key" || "$key" == -* ]]; then
      verdict=invalid
    elif ! orig=$("$REGISTER_BIN" resolve "$key" 2>/dev/null); then
      # Only stdout is the path. The engine may write warnings to stderr.
      # A fallback only for a handle no record has, as in fileref-open.sh.
      if [[ -n "$moving" && "$key" == *:latest ]] \
         && ! "$REGISTER_BIN" resolve --record "$key" 2>/dev/null | grep -q '^id:' \
         && highest "${key%:latest}"; then
        verdict=fallback; detail="${key%:latest}:v$version  $orig"
      else
        verdict=unreachable; detail=$("$REGISTER_BIN" resolve "$key" 2>&1 >/dev/null)
      fi
    elif [[ -z "$want" && -n "$moving" ]]; then
      verdict=follows; detail="$orig"
    elif [[ -z "$want" ]]; then
      verdict="no sha256"; detail="$orig"
    else
      have=$(/usr/bin/shasum -a 256 -- "$orig" 2>/dev/null | cut -d' ' -f1)
      if [[ -z "$have" ]]; then verdict=unreachable
      elif [[ "$have" == "${(L)want}" ]]; then verdict=unchanged
      else verdict=changed; fi
      detail="$orig"
    fi
    # A fixed placeholder's aka is a label. When the handle has moved to
    # another record, the label says something else than the id opens.
    if [[ -z "$moving" && "$verdict" != unreachable && "$verdict" != invalid ]]; then
      label=$(field aka "$ref")
      if [[ -n "$label" && "$label" != -* ]] \
         && other=$("$REGISTER_BIN" resolve "$label" 2>/dev/null) && [[ "$other" != "$orig" ]]; then
        verdict=mismatch; detail="$orig, but $label is $other"
      fi
    fi
  fi
  [[ "$verdict" == unchanged || "$verdict" == follows ]] || rc=1
  print -r -- "${(r:12:)verdict} $ref${detail:+  →  $detail}"
done
exit $rc
