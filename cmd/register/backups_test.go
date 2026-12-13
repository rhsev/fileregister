package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	uninorm "golang.org/x/text/unicode/norm"
)

// writeBackups puts the user's list into home.
func writeBackups(t *testing.T, home, text string) {
	t.Helper()
	dir := filepath.Join(home, ".config", "fileregister")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "backups"), text)
}

// A line that starts with / or ~ is a folder, any other a folder name. A
// name in either Unicode form matches, and a folder does not match its
// neighbour with a longer name.
func TestListedBackups(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("UNISON", "")
	writeBackups(t, home, "# clones and versions\n\n/Volumes/disk/Text Kopie\n~/Sicherung/Verträge/\n.stversions\n/\n")

	cases := map[string]string{
		"/Volumes/disk/Text Kopie/a.md":                       "in the backup '/Volumes/disk/Text Kopie'",
		"/Volumes/disk/Text Kopie 2/a.md":                     "",
		"/Volumes/disk/Text Kopie":                            "",
		filepath.Join(home, "Sicherung/Verträge/b.md"):        "in the backup '~/Sicherung/Verträge/'",
		uninorm.NFD.String(home + "/Sicherung/Verträge/b.md"): "in the backup '~/Sicherung/Verträge/'",
		"/Users/me/Notes/.stversions/c.md":                    "in the backup '.stversions'",
		"/Users/me/Notes/.stversions.md":                      "",
		"/Users/me/Notes/d.md":                                "",
	}
	for p, want := range cases {
		if got := trashOrBackup(p); got != want {
			t.Errorf("trashOrBackup(%q) = %q, want %q", p, got, want)
		}
	}

	// A changed list counts from the next question on.
	writeBackups(t, home, "/Volumes/other\n")
	if got := trashOrBackup("/Volumes/disk/Text Kopie/a.md"); got != "" {
		t.Errorf("an entry taken off the list still counts: %q", got)
	}
	if got := trashOrBackup("/Volumes/other/a.md"); got == "" {
		t.Error("a new entry does not count")
	}

	// No list, no extra places.
	if err := os.Remove(filepath.Join(home, ".config", "fileregister", "backups")); err != nil {
		t.Fatal(err)
	}
	if got := trashOrBackup("/Volumes/other/a.md"); got != "" {
		t.Errorf("without a list: %q", got)
	}
}

// A folder on the list is treated like the Trash: audit reports a record
// whose bookmark followed its file there, and repair binds the record to the
// file outside that carries the id.
func TestFileInListedBackupIsReboundToItsSuccessor(t *testing.T) {
	notes, home, _, dir, parked := parkedCaseIn(t, "Klon")
	anchor := engineBin(t)
	writeBackups(t, home, filepath.Join(dir, "Klon")+"\n")
	if err := os.MkdirAll(filepath.Join(dir, "new"), 0755); err != nil {
		t.Fatal(err)
	}
	successor := filepath.Join(dir, "new", "doc.txt")
	writeFile(t, successor, "original")
	stampSyncID(t, anchor, successor, "800000002")

	stub := engineStub{Real: anchor, ByID: map[string][]string{"800000002": {parked, successor}}}.script(t)
	env := refreshEnv(t, notes, home, stub)

	stdout, _, code := runGoAudit(t, env)
	if code != 1 || !strings.Contains(stdout, "IN TRASH OR BACKUP (1)") {
		t.Errorf("audit: exit %d\n%s", code, stdout)
	}
	stdout, _, code = runGoRepair(t, env)
	if code != 0 || !strings.Contains(stdout, "in the backup '") || !strings.Contains(stdout, "Found: "+successor) {
		t.Errorf("repair: exit %d\n%s", code, stdout)
	}
	if got, _, _ := runGoResolve(t, env, "800000002"); strings.TrimSpace(got) != successor {
		t.Errorf("resolve after repair = %q, want %q", got, successor)
	}
}
