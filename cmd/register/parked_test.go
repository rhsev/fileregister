package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// followsIntoBackup tells whether the engine still finds a file that a sync
// moved into a dot folder such as .unison/backup. A macOS bookmark follows it.
// The Linux engine walks no dot folder but the Trash, so there the record is
// broken, and repair finds the file that carries the id the same way.
var followsIntoBackup = runtime.GOOS == "darwin"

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
	return parkedCaseIn(t, filepath.Join(".unison", "backup"))
}

// parkedCaseIn is parkedCase with the backup folder at <dir>/<rel>.
func parkedCaseIn(t *testing.T, rel string) (notes, home, blob, dir, parked string) {
	t.Helper()
	anchor := engineBin(t)
	home = t.TempDir()
	notes = t.TempDir()
	if err := os.MkdirAll(filepath.Join(notes, "collections"), 0755); err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "old"), 0755); err != nil {
		t.Fatal(err)
	}
	orig := filepath.Join(dir, "old", "doc.txt")
	writeFile(t, orig, "original")
	blob = engineSave(t, anchor, orig)
	share := filepath.Join(home, ".local", "share", "fileregister")
	if err := os.MkdirAll(share, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(share, "bookmarks.json"), `{"800000002":"`+blob+`"}`)
	writeFile(t, filepath.Join(notes, "collections", "inbox.jsonl"),
		`{"type":"ref","id":"800000002","binder":["Docs"],"filename":"doc.txt"}`+"\n")
	if _, stderr, code := runGoRefresh(t, refreshEnv(t, notes, home, anchor)); code != 0 {
		t.Fatalf("first refresh: exit %d\n%s", code, stderr)
	}

	backup := filepath.Join(dir, rel)
	if err := os.MkdirAll(backup, 0755); err != nil {
		t.Fatal(err)
	}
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
	if err := os.MkdirAll(filepath.Join(dir, "new"), 0755); err != nil {
		t.Fatal(err)
	}
	successor := filepath.Join(dir, "new", "doc.txt")
	writeFile(t, successor, "original")
	stampSyncID(t, anchor, successor, "800000002")

	stub := engineStub{Real: anchor, ByID: map[string][]string{"800000002": {parked, successor}}}.script(t)
	env := refreshEnv(t, notes, home, stub)

	stdout, _, code := runGoAudit(t, env)
	if followsIntoBackup {
		if code != 1 || !strings.Contains(stdout, "IN TRASH OR BACKUP (1)") || !strings.Contains(stdout, parked) {
			t.Errorf("audit: exit %d\n%s", code, stdout)
		}
	} else if code != 1 || !strings.Contains(stdout, "BROKEN BOOKMARK (1)") {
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
	if !followsIntoBackup {
		// The engine does not find the file, and nothing else carries the id.
		if code != 1 || !strings.Contains(stdout, "Found 1 broken bookmark(s).") {
			t.Errorf("repair: exit %d\n%s", code, stdout)
		}
		return
	}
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
	if err := os.MkdirAll(filepath.Join(dir, "old"), 0755); err != nil {
		t.Fatal(err)
	}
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

// Old versions in the Trash or a backup keep their binder metadata. audit
// counts them in one line per place and names no file; a file elsewhere that
// carries a binder without a record is still listed.
func TestAuditSumsUpTaggedFilesInTrashAndBackup(t *testing.T) {
	anchor := engineBin(t)
	notes := t.TempDir()
	env := identityEnv(t, notes, anchor)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	member := filepath.Join(dir, "a.txt")
	writeFile(t, member, "a")
	if _, e, code := runGoAdd(t, env, member, "--binder", "zzparkedbinder"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	backup := filepath.Join(dir, ".unison", "backup", "a.txt")
	trashed := filepath.Join(dir, ".Trash", "b.txt")
	ghost := filepath.Join(dir, "elsewhere", "ghost.txt")
	for _, f := range []string{backup, trashed, ghost} {
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, f, "x")
	}

	hits := map[string][]string{"zzparkedbinder": {member, backup, trashed, ghost}}
	stub := engineStub{Real: anchor, ByGroups: hits, ByTag: map[string][]string{"zzparkedbinder": {backup}}}.script(t)
	withStub := append(filterEnv(env, "FILEANCHOR"), "FILEANCHOR="+stub)

	out, _, code := runGoAudit(t, withStub)
	if code != 1 || !strings.Contains(out, "GHOST (itemprojects) [zzparkedbinder] ghost.txt") {
		t.Errorf("the ghost elsewhere is not listed: exit %d\n%s", code, out)
	}
	for _, want := range []string{
		"1 ghost entry(ies), 0 copy(ies)",
		"1 file(s) in Unison's backup carry a binder's metadata",
		"1 file(s) in the Trash carry a binder's metadata",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("audit lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, backup) || strings.Contains(out, trashed) {
		t.Errorf("audit names a file in the Trash or a backup:\n%s", out)
	}

	// Without the ghost nothing needs the user.
	hits["zzparkedbinder"] = []string{member, backup, trashed}
	stub = engineStub{Real: anchor, ByGroups: hits, ByTag: map[string][]string{"zzparkedbinder": {}}}.script(t)
	out, _, code = runGoAudit(t, append(filterEnv(env, "FILEANCHOR"), "FILEANCHOR="+stub))
	if code != 0 || !strings.Contains(out, "No ghost xattr entries found.") {
		t.Errorf("only old versions: exit %d\n%s", code, out)
	}
}
