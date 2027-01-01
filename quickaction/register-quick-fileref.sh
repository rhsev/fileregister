#!/bin/zsh
# register-quick-fileref — Finder Quick Action: put a .ref placeholder for
# each selected file into a folder. The placeholder points to the original by
# its fileregister id. It is a Markdown file with frontmatter (type: fileref,
# id, aka, filename, created, sha256) and no record of its own; like any file
# it can be added to a binder by hand. Text below the frontmatter is free.
#
# What is accepted as an original:
#   - a regular file (no folder, so no package either),
#   - not a .ref itself,
#   - of any type, unless ~/.config/fileregister/fileref-types exists; then
#     only the extensions listed there (one per line, # comments).
#
# An original without a record of its own is added to the register first, to
# no binder.
#
# Two kinds. A fixed placeholder is `<original name>.ref` and holds the id and
# the sha256 of this version. A moving one holds only a handle of the original
# and follows it when the handle moves to another record; it is named after
# the handle (`model-north:latest` gives `model-north-latest.xlsx.ref`). The
# choice is offered when the original has a handle. An existing file is never
# overwritten.
#
# Environment resolution as in register-quick-add.sh (Automator has no shell
# config). Headless mode (tests/scripting): REGISTER_QA_DEST=<folder> skips
# the dialogs and writes the result to stdout; REGISTER_QA_FOLLOW=<handle>
# makes moving placeholders, otherwise they are fixed.

set -u

FIXED_LABEL="This version"
FOLLOW_PREFIX="Follow "

ENV_FILE="$HOME/.config/fileregister/quickaction.env"
[[ -r "$ENV_FILE" ]] && source "$ENV_FILE"
[[ -n "${GRUBBER_SET:-}" ]]    && export GRUBBER_SET
[[ -n "${GRUBBER_NOTES:-}" ]]  && export GRUBBER_NOTES
[[ -n "${GRUBBER_CONFIG:-}" ]] && export GRUBBER_CONFIG
export PATH="$HOME/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"
# An explicit REGISTER_BIN wins. Without one: ~/bin, then Homebrew, then PATH.
[ -n "${REGISTER_BIN:-}" ] || REGISTER_BIN=$(command -v register) || REGISTER_BIN="$HOME/bin/register"

headless() { [[ -n "${REGISTER_QA_DEST:-}" ]] }

dialog() {
  osascript -e 'on run argv' \
            -e 'display dialog (item 1 of argv) with title "fileregister" buttons {"OK"} default button 1' \
            -e 'end run' -- "$1" >/dev/null 2>&1
}

die() {
  if headless; then print -r -- "Error: $1" >&2; exit 1; fi
  # Automator answers an exit code other than 0 with an error message of its
  # own, which says nothing. The dialog has said what there is to say.
  dialog "$1"
  exit 0
}

(( $# > 0 )) || die "No files given."
[[ -x "$REGISTER_BIN" ]] || die "register not found: $REGISTER_BIN — set REGISTER_BIN in $ENV_FILE."

# --- the allowed extensions, empty for all ------------------------------------
TYPES_FILE="$HOME/.config/fileregister/fileref-types"
types=()
if [[ -r "$TYPES_FILE" ]]; then
  types=("${(@f)$(grep -v '^[[:space:]]*#' "$TYPES_FILE" | sed -E 's/^[[:space:]]*\.?//; s/[[:space:]]+$//' | grep -v '^$')}")
  types=(${types:#})
  (( ${#types} > 0 )) || die "$TYPES_FILE names no extension."
fi
types=(${(L)types})

# --- the destination folder ---------------------------------------------------
if headless; then
  dest="$REGISTER_QA_DEST"
else
  dest=$(osascript <<'EOS'
try
  return POSIX path of (choose folder with prompt "Put the placeholder into which folder?")
on error
  return ""
end try
EOS
  )
  [[ -z "$dest" ]] && exit 0   # cancelled
fi
dest="${dest%/}"
[[ -d "$dest" ]] || die "Not a folder: $dest"

# yq <text>: the text as a double-quoted YAML scalar.
yq() {
  local t="${1//\\/\\\\}"
  print -rn -- "\"${t//\"/\\\"}\""
}

# own_id <file>: the id of the file's own record, empty when it has none.
own_id() {
  "$REGISTER_BIN" of "$1" 2>/dev/null | sed -n -E 's/^id:[[:space:]]*([0-9]+)$/\1/p' | head -n 1
}

# --- one placeholder per original ---------------------------------------------
made=0
report=""
note() { report+="$1"$'\n' }

for orig in "$@"; do
  name="${orig:t}"
  ext="${(L)orig:e}"

  [[ -d "$orig" ]]         && { note "$name: refused, it is a folder or a package."; continue }
  [[ -f "$orig" ]]         || { note "$name: refused, not a file."; continue }
  [[ "$ext" == ref ]]      && { note "$name: refused, it is a placeholder itself."; continue }
  (( ${#types} == 0 || ${types[(Ie)$ext]} )) || { note "$name: refused, '.$ext' is not listed in $TYPES_FILE."; continue }

  # The original's id. A file that has no record of its own yet (never added,
  # or a copy of a registered file) is added first, to no binder.
  added=""
  id=$(own_id "$orig")
  if [[ -z "$id" ]]; then
    add_out=$(REGISTER_BINDER= "$REGISTER_BIN" add "$orig" 2>&1) \
      || { note "$name: refused, register add failed. $add_out"; continue }
    id=$(own_id "$orig")
    [[ -n "$id" ]] || { note "$name: refused, register add left it without an id. $add_out"; continue }
    added=", original newly registered"
  fi

  aka_line=$("$REGISTER_BIN" resolve --record "$id" 2>/dev/null | sed -n -E 's/^aka:[[:space:]]*//p' | head -n 1)
  akas=("${(@s:, :)aka_line}")
  akas=(${akas:#})

  # Fixed or moving. An original with a handle can be followed by that handle
  # instead of being pinned by its id; `follow` then holds the handle.
  follow=""
  if (( ${#akas} > 0 )); then
    if headless; then
      follow="${REGISTER_QA_FOLLOW:-}"
      if [[ -n "$follow" ]] && (( ! ${akas[(Ie)$follow]} )); then
        note "$name: refused, it has no handle '$follow'."
        continue
      fi
    else
      choices=("$FIXED_LABEL")
      for a in $akas; do choices+=("$FOLLOW_PREFIX$a"); done
      picked=$(osascript - "$name" "${choices[@]}" <<'EOS'
on run argv
  set sel to choose from list (rest of argv) with title "fileregister" with prompt "Placeholder for " & (item 1 of argv) & ":" default items {item 2 of argv}
  if sel is false then return ""
  return item 1 of sel
end run
EOS
      )
      [[ -n "$picked" ]] || { note "$name: skipped."; continue }
      [[ "$picked" == "$FOLLOW_PREFIX"* ]] && follow="${picked#$FOLLOW_PREFIX}"
    fi
  elif headless && [[ -n "${REGISTER_QA_FOLLOW:-}" ]]; then
    note "$name: refused, it has no handle '$REGISTER_QA_FOLLOW'."
    continue
  fi

  # Frontmatter as in a binder note's block; free text may follow it.
  if [[ -n "$follow" ]]; then
    # Moving: named after the handle, because the original's name changes
    # with the version. Neither id nor sha256, both belong to one version.
    refname="${${follow//:/-}//\//-}${ext:+.$ext}.ref"
    body="---"$'\n'"type: fileref"$'\n'"aka: $(yq "$follow")"$'\n'"created: $(date +%F)"$'\n'"---"$'\n'
    kind="follows $follow"
  else
    sum=$(/usr/bin/shasum -a 256 -- "$orig" 2>/dev/null | cut -d' ' -f1)
    [[ ${#sum} == 64 ]] || { note "$name: refused, could not read the file for its sha256."; continue }
    # The first handle that is no moving `:latest` one, as a label.
    labels=(${akas:#*:latest})
    refname="$name.ref"
    body="---"$'\n'"type: fileref"$'\n'"id: \"$id\""$'\n'
    (( ${#labels} > 0 )) && body+="aka: $(yq "$labels[1]")"$'\n'
    body+="filename: $(yq "$name")"$'\n'"created: $(date +%F)"$'\n'"sha256: $sum"$'\n'"---"$'\n'
    kind="fixed"
  fi

  ref="$dest/$refname"
  [[ -e "$ref" || -L "$ref" ]] && { note "$name: refused, $ref exists."; continue }

  # noclobber: a file that appeared in the meantime is not overwritten.
  if ! ( set -o noclobber; print -r -- "$body" > "$ref" ) 2>/dev/null
  then
    note "$name: refused, could not write $ref."
    continue
  fi

  (( made++ ))
  note "$name: $refname in $dest ($kind)$added."
done

report="$made placeholder(s) made."$'\n'"$report"
if headless; then
  print -r -- "$report"
  (( made == $# ))
  exit
fi
dialog "$report"
exit 0   # see die
