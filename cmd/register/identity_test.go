package main

import (
	"github.com/rhsev/fileregister/v2/internal/index"

	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// identityEnv keeps ONE home (one bookmark db) across add and remove calls.
func identityEnv(t *testing.T, notes, anchor string) []string {
	t.Helper()
	env := filterEnv(os.Environ(), "GRUBBER_SET")
	for _, k := range []string{"GRUBBER_NOTES", "HOME", "FILEANCHOR", "REGISTER_BINDER"} {
		env = filterEnv(env, k)
	}
	return append(env, "GRUBBER_NOTES="+notes, "HOME="+t.TempDir(), "FILEANCHOR="+anchor)
}

// fileMeta reads one fileanchor meta key: values for id/groups, value for sync.
func fileMeta(t *testing.T, anchor, path, key string) []string {
	t.Helper()
	cmd := exec.Command(anchor, "--sync-name", "com.fileregister.id#S")
	cmd.Stdin = strings.NewReader(`{"op":"get_meta","path":` + jsonString(path) + `,"key":"` + key + `"}` + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("get_meta %s: %v", key, err)
	}
	var resp struct {
		Value  *string  `json:"value"`
		Values []string `json:"values"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Value != nil {
		return []string{*resp.Value}
	}
	return resp.Values
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// inboxByFilename returns the inbox records keyed by filename.
func inboxByFilename(t *testing.T, notes string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, line := range strings.Split(mustRead(t, filepath.Join(notes, "collections", "inbox.jsonl")), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("inbox line %q: %v", line, err)
		}
		out[rec["filename"].(string)] = rec
	}
	return out
}

func binders(rec map[string]any) string {
	var names []string
	for _, b := range rec["binder"].([]any) {
		names = append(names, b.(string))
	}
	return strings.Join(names, ",")
}

// A copy (cp, Finder's Duplicate) carries the original's id xattrs. It must
// not be taken for the registered file: removing the copy used to remove the
// original from its binder, and adding it used to add the original instead.
func TestCopyIsNotTheOriginal(t *testing.T) {
	anchor := engineBin(t)
	notes := t.TempDir()
	env := identityEnv(t, notes, anchor)
	dir := t.TempDir()
	orig := filepath.Join(dir, "a.txt")
	writeFile(t, orig, "a")

	if _, e, code := runGoAdd(t, env, orig, "--binder", "alpha"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	origID := fileMeta(t, anchor, orig, "id")
	dup := filepath.Join(dir, "copy.txt")
	if out, err := copyKeepingAttrs(orig, dup).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	if got := fileMeta(t, anchor, dup, "id"); strings.Join(got, " ") != strings.Join(origID, " ") {
		t.Fatalf("precondition: cp should copy the id xattr, got %v want %v", got, origID)
	}

	_, errOut, _ := runGoRemove(t, env, dup, "--binder", "alpha")
	if !strings.Contains(errOut, "Not a member of binder 'alpha'") {
		t.Errorf("remove on the copy: stderr %q", errOut)
	}
	if got := binders(inboxByFilename(t, notes)["a.txt"]); got != "alpha" {
		t.Errorf("the original lost its binder through the copy: %q", got)
	}

	if _, e, code := runGoAdd(t, env, dup, "--binder", "beta"); code != 0 {
		t.Fatalf("add copy: %d %s", code, e)
	}
	recs := inboxByFilename(t, notes)
	if got := binders(recs["a.txt"]); got != "alpha" {
		t.Errorf("adding the copy changed the original's record: %q", got)
	}
	cp, ok := recs["copy.txt"]
	if !ok || binders(cp) != "beta" || cp["id"] == recs["a.txt"]["id"] {
		t.Fatalf("the copy was not registered on its own: %v", cp)
	}
	if got := fileMeta(t, anchor, dup, "id"); len(got) != 1 || got[0] != cp["id"] {
		t.Errorf("the copy still carries the original's id: %v (own id %v)", got, cp["id"])
	}
}

// iCloud Drive strips kMDItemInformation but keeps the #S copy of the id; a
// re-add must find the file's record through it, not mint a second identity.
func TestAddFindsTheIdThroughSyncCopy(t *testing.T) {
	anchor := engineBin(t)
	notes := t.TempDir()
	env := identityEnv(t, notes, anchor)
	f := filepath.Join(t.TempDir(), "d.txt")
	writeFile(t, f, "d")

	if _, e, code := runGoAdd(t, env, f, "--binder", "x"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	id := fileMeta(t, anchor, f, "sync")[0]
	if out, err := stripIDAttr(f); err != nil {
		t.Fatalf("strip id: %v %s", err, out)
	}

	if _, e, code := runGoAdd(t, env, f, "--binder", "y"); code != 0 {
		t.Fatalf("re-add: %d %s", code, e)
	}
	recs := inboxByFilename(t, notes)
	if len(recs) != 1 || recs["d.txt"]["id"] != id || binders(recs["d.txt"]) != "x,y" {
		t.Errorf("re-add forked the identity: %v", recs)
	}
	if got := fileMeta(t, anchor, f, "sync"); got[0] != id {
		t.Errorf("#S was overwritten: %v, want %s", got, id)
	}
}

// An index file add cannot read hides records; going on would mint a second
// id for a file that already has one there.
func TestAddStopsOnAnUnreadableIndex(t *testing.T) {
	anchor := engineBin(t)
	notes := seedInbox(t, `{"type":"ref","id":"1","binder":["keep"],"url":"https://example.com/"}`)
	archive := filepath.Join(notes, "collections", "archive.jsonl")
	writeFile(t, archive, `{"type":"ref","id":"2","binder":["x"],"filename":"a.txt"}`+"\n")
	if err := os.Chmod(archive, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(archive, 0644) }()

	f := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, f, "a")
	_, errOut, code := runGoAdd(t, identityEnv(t, notes, anchor), f, "--binder", "x")
	if code != 1 || !strings.Contains(errOut, "archive.jsonl") {
		t.Fatalf("add went ahead: code %d, stderr %q", code, errOut)
	}
	if inbox := mustRead(t, filepath.Join(notes, "collections", "inbox.jsonl")); strings.Contains(inbox, "a.txt") {
		t.Errorf("add wrote a record despite the unreadable index:\n%s", inbox)
	}
}

// A file whose id xattr cannot be written (read-only, locked) must keep one
// identity: the second add finds it by its bookmark instead of minting anew.
func TestReadOnlyFileKeepsOneIdentity(t *testing.T) {
	anchor := engineBin(t)
	notes := t.TempDir()
	env := identityEnv(t, notes, anchor)
	f := filepath.Join(t.TempDir(), "locked.txt")
	writeFile(t, f, "l")
	if err := os.Chmod(f, 0444); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(f, 0644) }()

	_, errOut, code := runGoAdd(t, env, f, "--binder", "x")
	if code != 0 {
		t.Fatalf("add: %d %s", code, errOut)
	}
	if !strings.Contains(errOut, "could not store id") {
		t.Errorf("no warning about the unwritable id: %q", errOut)
	}
	if _, e, code := runGoAdd(t, env, f, "--binder", "y"); code != 0 {
		t.Fatalf("re-add: %d %s", code, e)
	}
	recs := inboxByFilename(t, notes)
	if len(recs) != 1 || binders(recs["locked.txt"]) != "x,y" {
		t.Errorf("a second identity was minted: %v", recs)
	}
}

// audit names a copy as a copy of its registered original.
func TestCopiedFromNamesTheOriginal(t *testing.T) {
	anchor := engineBin(t)
	env := identityEnv(t, t.TempDir(), anchor)
	dir := t.TempDir()
	orig, dup := filepath.Join(dir, "a.txt"), filepath.Join(dir, "a Kopie.txt")
	writeFile(t, orig, "a")
	if _, e, code := runGoAdd(t, env, orig, "--binder", "x"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	if err := copyKeepingAttrs(orig, dup).Run(); err != nil {
		t.Fatal(err)
	}

	restore := setEnv(t, env)
	defer restore()
	index.ResetEngine()
	defer index.ResetEngine()
	db, _ := index.LoadDB()
	id, from := index.CopiedFrom(db, dup)
	if id == "" || !index.PathsEqual(from, orig) {
		t.Errorf("CopiedFrom(copy) = %q, %q", id, from)
	}
	if id, _ := index.CopiedFrom(db, orig); id != "" {
		t.Errorf("the original counts as a copy of %s", id)
	}
}

func runOf(t *testing.T, env []string, path string) (string, string, int) {
	t.Helper()
	return runGoOf(t, env, path)
}

// of must not take a broken engine for "no id", nor a copy or a same-named
// file for the registered one.
func TestOfTellsFilesApart(t *testing.T) {
	anchor := engineBin(t)
	notes := t.TempDir()
	env := identityEnv(t, notes, anchor)
	dir := t.TempDir()
	nfc := "Rechnung-Müller.pdf"
	orig := filepath.Join(dir, nfc)
	writeFile(t, orig, "o")
	if _, e, code := runGoAdd(t, env, orig, "--binder", "x"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	dup := filepath.Join(dir, "Kopie.pdf")
	if err := copyKeepingAttrs(orig, dup).Run(); err != nil {
		t.Fatal(err)
	}

	if out, _, code := runOf(t, env, dup); code != 1 || !strings.Contains(out, "A copy of record") {
		t.Errorf("of on a copy: %d %q", code, out)
	}

	// Strip the id: the bookmark still finds the file, on macOS also under its
	// NFD name. On Linux that name is another file (ext4 keeps both forms
	// apart), so there the file is asked about by the name it has.
	if err := clearAttrs(orig); err != nil {
		t.Fatal(err)
	}
	nfd := filepath.Join(dir, "Rechnung-Müller.pdf")
	if runtime.GOOS != "darwin" {
		nfd = orig
	}
	if out, errOut, code := runOf(t, env, nfd); code != 0 || !strings.Contains(out, "binder:   x") ||
		!strings.Contains(errOut, "found by its bookmark") {
		t.Errorf("of by bookmark: %d %q %q", code, out, errOut)
	}

	other := filepath.Join(t.TempDir(), nfc)
	writeFile(t, other, "someone else's")
	if _, errOut, code := runOf(t, env, other); code != 1 || !strings.Contains(errOut, "are other files") {
		t.Errorf("of on a same-named file: %d %q", code, errOut)
	}

	broken := append(env, "FILEANCHOR=/nonexistent/fileanchor")
	if _, errOut, code := runOf(t, broken, orig); code != 1 || !strings.Contains(errOut, "Error") {
		t.Errorf("of without an engine: %d %q", code, errOut)
	}
}
