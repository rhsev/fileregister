#!/bin/zsh
# test-fileref — runs the placeholder scripts against a register of its own.
#
#   quickaction/test-fileref.sh          (or: make test-fileref)
#
# Everything happens below a temporary folder that serves as HOME and holds
# the notes folder, so the real register is not touched. Needs a built
# ./register and a fileanchor engine (FILEANCHOR, or one on PATH). No dialog
# is shown: the scripts run in their headless modes, and nothing is opened.

set -u

QA="${0:A:h}"
export REGISTER_BIN="${REGISTER_BIN:-$QA:h/register}"
[[ -x "$REGISTER_BIN" ]] || { print -r -- "no register at $REGISTER_BIN; run 'make build' first" >&2; exit 2 }
if [[ -z "${FILEANCHOR:-}" ]]; then
  FILEANCHOR=$(command -v fileanchor) || { print -r -- "no fileanchor on PATH; set FILEANCHOR" >&2; exit 2 }
fi
export FILEANCHOR="${FILEANCHOR:A}"

box=$(mktemp -d "${TMPDIR:-/tmp}/fileref-test.XXXXXX") || exit 2
box="${box:A}"
trap 'rm -rf "$box"' EXIT
export HOME="$box/home"
export GRUBBER_NOTES="$box/notes"
unset GRUBBER_SET GRUBBER_CONFIG REGISTER_BINDER
mkdir -p "$HOME" "$GRUBBER_NOTES" "$box/work" "$box/project"
export FILEREF_HEADLESS=1

make_ref() { REGISTER_QA_DEST="$box/project" "$QA/register-quick-fileref.sh" "$@" }
open_ref() { "$QA/fileref-open.sh" "$@" }
check()    { "$QA/register-fileref-check.sh" "$@" }
version()  { "$QA/register-version.sh" "$@" }

pass=0
failed=0
ok()  { (( pass++ )) }
bad() { (( failed++ )); print -r -- "FAIL: $1" }

# is <what> <got> <want>
is() { if [[ "$2" == "$3" ]]; then ok; else bad "$1: got '$2', want '$3'"; fi }
# has <what> <text> <part>
has() { if [[ "$2" == *"$3"* ]]; then ok; else bad "$1: '$3' is not in '$2'"; fi }
# rc <what> <got> <want>
rc() { is "$1 (exit code)" "$2" "$3" }

w="$box/work"
p="$box/project"

# --- a fixed placeholder -----------------------------------------------------
print -r -- "first" > "$w/Modell Nord.md"
out=$(make_ref "$w/Modell Nord.md" 2>&1); rc "make fixed" $? 0
has "make fixed" "$out" "(fixed), original newly registered"
ref="$p/Modell Nord.md.ref"
[[ -f "$ref" ]] && ok || bad "make fixed: no $ref"
has "fixed has an id" "$(cat "$ref" 2>/dev/null)" 'id: "'
has "fixed has a sha256" "$(cat "$ref" 2>/dev/null)" 'sha256: '
is "open fixed" "$(open_ref "$ref" 2>/dev/null)" "$w/Modell Nord.md"
out=$(check "$ref"); rc "check unchanged" $? 0
has "check unchanged" "$out" "unchanged"

out=$(make_ref "$w/Modell Nord.md" 2>&1); rc "make twice" $? 1
has "make twice" "$out" "exists"

# The original moves and is renamed: the placeholder still opens it.
mkdir "$w/archive"
mv "$w/Modell Nord.md" "$w/archive/Modell Nord alt.md"
is "open after move" "$(open_ref "$ref" 2>/dev/null)" "$w/archive/Modell Nord alt.md"

print -r -- "second" > "$w/archive/Modell Nord alt.md"
out=$(check "$ref"); rc "check changed" $? 1
has "check changed" "$out" "changed"

# --- what is refused ---------------------------------------------------------
mkdir "$w/Paket.pages"
out=$(make_ref "$w/Paket.pages" 2>&1); rc "refuse a package" $? 1
has "refuse a package" "$out" "folder or a package"
print x > "$w/bild.heic"
print x > "$w/LIESMICH"
out=$(make_ref "$w/bild.heic" "$w/LIESMICH" 2>&1); rc "any type" $? 0
is "any type opens" "$(open_ref "$p/bild.heic.ref" 2>/dev/null)" "$w/bild.heic"
is "no extension opens" "$(open_ref "$p/LIESMICH.ref" 2>/dev/null)" "$w/LIESMICH"
rm "$p/bild.heic.ref" "$p/LIESMICH.ref"
mkdir -p "$HOME/.config/fileregister"
print -r -- $'# only these\n.TXT\nmd' > "$HOME/.config/fileregister/fileref-types"
out=$(make_ref "$w/bild.heic" 2>&1); rc "refuse a type" $? 1
has "refuse a type" "$out" "'.heic' is not listed"
print x > "$w/erlaubt.txt"
out=$(make_ref "$w/erlaubt.txt" 2>&1); rc "a listed type" $? 0
rm "$HOME/.config/fileregister/fileref-types" "$p/erlaubt.txt.ref"
out=$(make_ref "$ref" 2>&1); rc "refuse a placeholder" $? 1
has "refuse a placeholder" "$out" "placeholder itself"

print -r -- "no frontmatter" > "$p/leer.ref"
out=$(open_ref "$p/leer.ref" 2>&1); rc "open without frontmatter" $? 1
has "open without frontmatter" "$out" "type: fileref"
print -r -- $'---\ntype: fileref\nid: "999"\n---' > "$p/tot.ref"
out=$(open_ref "$p/tot.ref" 2>&1); rc "open a dead id" $? 1
has "open a dead id" "$out" "cannot be found"
out=$(check "$p/tot.ref"); rc "check a dead id" $? 1
has "check a dead id" "$out" "unreachable"
out=$(check "$p/leer.ref"); has "check without frontmatter" "$out" "invalid"
rm "$p/leer.ref" "$p/tot.ref"

# --- versions ----------------------------------------------------------------
print one > "$w/fin-1.txt"
print two > "$w/fin-2.txt"
print three > "$w/fin-3.txt"
out=$(version "$w/fin-1.txt" finanz 2>&1); rc "version 1" $? 0
has "version 1" "$out" "finanz:v1 and finanz:latest"
is "v1 resolves" "$("$REGISTER_BIN" resolve finanz:v1 2>/dev/null)" "$w/fin-1.txt"
is "latest is v1" "$("$REGISTER_BIN" resolve finanz:latest 2>/dev/null)" "$w/fin-1.txt"

out=$(version "$w/fin-1.txt" finanz 2>&1); rc "version twice" $? 1
has "version twice" "$out" "already has the handle"
out=$(version "$w/fin-2.txt" "fin:anz" 2>&1); rc "name with a colon" $? 1

# Two placeholders for v1: one fixed, one that follows.
out=$(make_ref "$w/fin-1.txt" 2>&1); rc "make fixed v1" $? 0
out=$(REGISTER_QA_FOLLOW=finanz:latest make_ref "$w/fin-1.txt" 2>&1); rc "make moving" $? 0
has "make moving" "$out" "follows finanz:latest"
fixed="$p/fin-1.txt.ref"
moving="$p/finanz-latest.txt.ref"
[[ -f "$moving" ]] && ok || bad "make moving: no $moving"
has "fixed is labelled" "$(cat "$fixed" 2>/dev/null)" 'aka: "finanz:v1"'
if grep -q '^id:' "$moving" 2>/dev/null; then bad "moving has an id"; else ok; fi
out=$(REGISTER_QA_FOLLOW=nichts:latest make_ref "$w/fin-1.txt" 2>&1); rc "follow a missing handle" $? 1

out=$(version "$w/fin-2.txt" finanz 2>&1); rc "version 2" $? 0
has "version 2" "$out" "finanz:v2 and finanz:latest"
is "latest is v2" "$("$REGISTER_BIN" resolve finanz:latest 2>/dev/null)" "$w/fin-2.txt"
is "v1 keeps its handle" "$("$REGISTER_BIN" resolve finanz:v1 2>/dev/null)" "$w/fin-1.txt"
is "moving opens v2" "$(open_ref "$moving" 2>/dev/null)" "$w/fin-2.txt"
is "fixed opens v1" "$(open_ref "$fixed" 2>/dev/null)" "$w/fin-1.txt"
out=$(check "$fixed" "$moving"); rc "check fixed and moving" $? 0
has "check moving" "$out" "follows"

out=$(version --list finanz 2>&1); rc "list" $? 0
has "list v1" "$out" "finanz:v1"
has "list marks latest" "$out" "* $w/fin-2.txt"

# A file that has a record already takes the handle on that record.
REGISTER_BINDER= "$REGISTER_BIN" add "$w/fin-3.txt" >/dev/null 2>&1
out=$(version "$w/fin-3.txt" finanz 2>&1); rc "version 3" $? 0
has "version 3" "$out" "handle added to its record"
is "moving opens v3" "$(open_ref "$moving" 2>/dev/null)" "$w/fin-3.txt"

# --- :latest is gone: fall back on the highest version -----------------------
"$REGISTER_BIN" aka finanz:latest --remove finanz:latest >/dev/null 2>&1
out=$(open_ref "$moving" 2>/dev/null); rc "fallback" $? 0
is "fallback opens v3" "$out" "$w/fin-3.txt"
has "fallback says so" "$(open_ref "$moving" 2>&1 >/dev/null)" "Opening finanz:v3 instead"
out=$(check "$moving"); rc "check fallback" $? 1
has "check fallback" "$out" "fallback"
has "check fallback names the version" "$out" "finanz:v3"

print -r -- $'---\ntype: fileref\naka: "nichts:latest"\n---' > "$p/nichts.ref"
out=$(open_ref "$p/nichts.ref" 2>&1); rc "no version to fall back on" $? 1
has "no version to fall back on" "$out" "no nichts:vN"
rm "$p/nichts.ref"

# A record has :latest but its file is gone: an error, no older version.
print gone > "$w/weg-1.txt"; print gone2 > "$w/weg-2.txt"
version "$w/weg-1.txt" weg >/dev/null 2>&1
version "$w/weg-2.txt" weg >/dev/null 2>&1
print -r -- $'---\ntype: fileref\naka: "weg:latest"\n---' > "$p/weg.ref"
rm "$w/weg-2.txt"
out=$(open_ref "$p/weg.ref" 2>&1); rc "latest's file is gone" $? 1
has "latest's file is gone" "$out" "cannot be found"
out=$(check "$p/weg.ref"); has "check: latest's file is gone" "$out" "unreachable"
rm "$p/weg.ref"

# --- the label of a fixed placeholder moves to another record ----------------
"$REGISTER_BIN" aka finanz:v1 --remove finanz:v1 >/dev/null 2>&1
"$REGISTER_BIN" aka finanz:v2 --add finanz:v1 >/dev/null 2>&1
is "id wins over a moved label" "$(open_ref "$fixed" 2>/dev/null)" "$w/fin-1.txt"
out=$(check "$fixed"); rc "check mismatch" $? 1
has "check mismatch" "$out" "mismatch"

# --- names -------------------------------------------------------------------
odd="$w/Größe \"A\" & B's.txt"
print odd > "$odd"
out=$(make_ref "$odd" 2>&1); rc "odd name" $? 0
is "odd name opens" "$(open_ref "$p/${odd:t}.ref" 2>/dev/null)" "$odd"

# --- how the frontmatter may be written ---------------------------------------
"$REGISTER_BIN" aka finanz:v3 --add 'a"b' >/dev/null 2>&1
out=$(REGISTER_QA_FOLLOW='a"b' make_ref "$w/fin-3.txt" 2>&1); rc "handle with a quote" $? 0
is "handle with a quote opens" "$(open_ref "$p/a\"b.txt.ref" 2>/dev/null)" "$w/fin-3.txt"
print -r -- $'---\ntype: fileref\naka: \'finanz:v3\'\n---' > "$p/single.ref"
is "single quotes open" "$(open_ref "$p/single.ref" 2>/dev/null)" "$w/fin-3.txt"
has "single quotes compare" "$(check "$p/single.ref")" "follows"
printf -- '---\r\ntype: fileref\r\naka: finanz:v3\r\n---\r\n' > "$p/crlf.ref"
is "CRLF opens" "$(open_ref "$p/crlf.ref" 2>/dev/null)" "$w/fin-3.txt"
has "CRLF compares" "$(check "$p/crlf.ref")" "follows"
rm "$p/single.ref" "$p/crlf.ref" "$p/a\"b.txt.ref"

# --- the newest version's file is gone: the next one still gets its number ---
print new > "$w/weg-3.txt"
out=$(version "$w/weg-3.txt" weg 2>&1); rc "version after a deleted one" $? 0
has "version after a deleted one" "$out" "weg:v3 and weg:latest"
is "latest moved off the deleted one" "$("$REGISTER_BIN" resolve weg:latest 2>/dev/null)" "$w/weg-3.txt"
has "list shows the deleted one" "$(version --list weg 2>&1)" "(file not found)"

# --- register is found without REGISTER_BIN -----------------------------------
mkdir "$HOME/bin"
ln -s "$REGISTER_BIN" "$HOME/bin/register"
is "register from ~/bin" "$(env -u REGISTER_BIN "$QA/fileref-open.sh" "$ref" 2>/dev/null)" "$w/archive/Modell Nord alt.md"

# --- the Quick Action's way with dialogs --------------------------------------
# A stand-in for osascript: it answers the folder dialog, which comes without
# arguments, and writes down what the other dialogs say. Automator shows an
# error of its own for an exit code other than 0, so a refusal has to exit 0.
cat > "$HOME/bin/osascript" <<STUB
#!/bin/sh
if [ \$# = 0 ]; then echo "$p/"; exit; fi
for last; do :; done
printf '%s\n' "\$last" >> "$box/dialogs"
STUB
chmod +x "$HOME/bin/osascript"
"$QA/register-quick-fileref.sh" "$w/Paket.pages"; rc "Quick Action, refused" $? 0
has "Quick Action says why" "$(cat "$box/dialogs" 2>/dev/null)" "folder or a package"
REGISTER_BIN=/nowhere "$QA/register-quick-fileref.sh" "$w/bild.heic"; rc "Quick Action, no register" $? 0
has "Quick Action misses register" "$(cat "$box/dialogs" 2>/dev/null)" "register not found: /nowhere"
rm "$HOME/bin/osascript"

# --- the app that opens placeholders (built, not started) ---------------------
app=$("$QA/make-fileref-app.sh" "$box" 2>/dev/null); rc "build the app" $? 0
is "the app declares .ref" "$(plutil -extract UTExportedTypeDeclarations.0.UTTypeTagSpecification.public\\.filename-extension.0 raw "$app/Contents/Info.plist" 2>/dev/null)" ref

# --- folder and binder -------------------------------------------------------
out=$(check --folder "$p"); has "check a folder" "$out" "${odd:t}.ref"
REGISTER_BINDER= "$REGISTER_BIN" add "$p/${odd:t}.ref" --binder probe >/dev/null 2>&1
out=$(check --binder probe); rc "check a binder" $? 0
has "check a binder" "$out" "unchanged"

print -r -- "$pass passed, $failed failed."
(( failed == 0 ))
