package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stampSyncID writes id on path the way a sync that carries extended
// attributes leaves it on the file it creates.
func stampSyncID(t *testing.T, anchor, path, id string) {
	t.Helper()
	cmd := exec.Command(anchor, "--sync-name", "com.fileregister.id#S")
	cmd.Stdin = strings.NewReader(`{"op":"set_meta","path":` + jsonString(path) + `,"key":"sync","value":"` + id + `","mode":"set"}` + "\n")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), `"ok":true`) {
		t.Fatalf("stamping %s: %v %s", path, err, out)
	}
}

// parkedCase registers <dir>/old/doc.txt and moves the folder old into
// Unison's backup, as a sync does with a folder renamed on the other side. It
// returns the notes folder, the home, the bookmark blob, the folder the notes
// lie in, and the file's place in the backup.
func parkedCase(t *testing.T) (notes, home, blob, dir, parked string) {
	t.Helper()
	anchor := engineBin(t)
	home = t.TempDir()
	notes = t.TempDir()
	os.MkdirAll(filepath.Join(notes, "collections"), 0755)
	dir, _ = filepath.EvalSymlinks(t.TempDir())
	os.MkdirAll(filepath.Join(dir, "old"), 0755)
	orig := filepath.Join(dir, "old", "doc.txt")
	writeFile(t, orig, "original")
	blob = engineSave(t, anchor, orig)
	share := filepath.Join(home, ".local", "share", "fileregister")
	os.MkdirAll(share, 0755)
	writeFile(t, filepath.Join(share, "bookmarks.json"), `{"800000002":"`+blob+`"}`)
	writeFile(t, filepath.Join(notes, "collections", "inbox.jsonl"),
		`{"type":"ref","id":"800000002","binder":["Docs"],"filename":"doc.txt"}`+"\n")
	if _, stderr, code := runGoRefresh(t, refreshEnv(t, notes, home, anchor)); code != 0 {
		t.Fatalf("first refresh: exit %d\n%s", code, stderr)
	}

	backup := filepath.Join(dir, ".unison", "backup")
	os.MkdirAll(backup, 0755)
	if err := os.Rename(filepath.Join(dir, "old"), filepath.Join(backup, "old")); err != nil {
		t.Fatal(err)
	}
	return notes, home, blob, dir, filepath.Join(backup, "old", "doc.txt")
}

// A sync that renames a folder moves the old folder into its backup and
// writes the files anew, with their id. The bookmark follows the old file.
// audit reports it, and repair binds the record to the file that carries the
// id outside the backup.
func TestFileInSyncBackupIsReboundToItsSuccessor(t *testing.T) {
	notes, home, _, dir, parked := parkedCase(t)
	anchor := engineBin(t)
	os.MkdirAll(filepath.Join(dir, "new"), 0755)
	successor := filepath.Join(dir, "new", "doc.txt")
	writeFile(t, successor, "original")
	stampSyncID(t, anchor, successor, "800000002")

	stub := engineStub{Real: anchor, ByID: map[string][]string{"800000002": {parked, successor}}}.script(t)
	env := refreshEnv(t, notes, home, stub)

	stdout, _, code := runGoAudit(t, env)
	if code != 1 || !strings.Contains(stdout, "IN TRASH OR BACKUP (1)") || !strings.Contains(stdout, parked) {
		t.Errorf("audit: exit %d\n%s", code, stdout)
	}

	stdout, _, code = runGoRepair(t, env)
	if code != 0 || !strings.Contains(stdout, "in Unison's backup") || !strings.Contains(stdout, "Found: "+successor) {
		t.Errorf("repair: exit %d\n%s", code, stdout)
	}
	if got, _, _ := runGoResolve(t, env, "800000002"); strings.TrimSpace(got) != successor {
		t.Errorf("resolve after repair = %q, want %q", got, successor)
	}
	if stdout, _, code = runGoRepair(t, env); code != 0 || !strings.Contains(stdout, "Nothing to repair") {
		t.Errorf("second repair: exit %d\n%s", code, stdout)
	}
}

// With no other file that carries the id, the record stays where it is and
// repair says so.
func TestFileInSyncBackupWithoutSuccessorStays(t *testing.T) {
	notes, home, _, _, parked := parkedCase(t)
	anchor := engineBin(t)
	stub := engineStub{Real: anchor, ByID: map[string][]string{"800000002": {parked}}}.script(t)
	env := refreshEnv(t, notes, home, stub)

	stdout, _, code := runGoRepair(t, env)
	if code != 1 || !strings.Contains(stdout, "No other file carries the id") {
		t.Errorf("repair: exit %d\n%s", code, stdout)
	}
	if got, _, _ := runGoResolve(t, env, "800000002"); strings.TrimSpace(got) != parked {
		t.Errorf("resolve = %q, want %q", got, parked)
	}
}

// A sync that replaces one file moves the old version into its backup and
// writes the new one in its place, with the id. The engine reports the new
// file in at_old_path, and repair binds the record to it without asking.
func TestReplacedFileInSyncBackupIsReboundInPlace(t *testing.T) {
	notes, home, blob, dir, parked := parkedCase(t)
	anchor := engineBin(t)
	os.MkdirAll(filepath.Join(dir, "old"), 0755)
	inPlace := filepath.Join(dir, "old", "doc.txt")
	writeFile(t, inPlace, "new version")
	stampSyncID(t, anchor, inPlace, "800000002")

	stub := engineStub{Real: anchor, Displaced: map[string][2]string{blob: {parked, inPlace}}}.script(t)
	env := refreshEnv(t, notes, home, stub)

	stdout, _, code := runGoRepair(t, env)
	if code != 0 || !strings.Contains(stdout, "the one in its old place carries the id") {
		t.Errorf("repair: exit %d\n%s", code, stdout)
	}
	if got, _, _ := runGoResolve(t, refreshEnv(t, notes, home, anchor), "800000002"); strings.TrimSpace(got) != inPlace {
		t.Errorf("resolve after repair = %q, want %q", got, inPlace)
	}
}
