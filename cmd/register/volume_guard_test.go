//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The guard decides whether "dead" may be said at all, so both branches are
// pinned. Against a directory the test controls, not the real /Volumes: the
// first version of this test asserted that /Volumes/lightning was mounted,
// which held on the author's Mac and failed on the first CI runner to see it.
func TestVolumeMountedGuard(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "mounted"), 0755); err != nil {
		t.Fatal(err)
	}
	old := volumesDir
	volumesDir = root
	defer func() { volumesDir = old }()

	cases := map[string]bool{
		"":                                 true, // no path is not a volume question
		"/Users/x/foo.pdf":                 true, // boot volume, always reachable
		"/private/tmp/foo.pdf":             true,
		root + "/mounted/users/x/foo.pdf":  true,  // the volume is there
		root + "/mounted":                  true,  // the volume root itself
		root + "/detached/users/x/foo.pdf": false, // it is not
		root + "/":                         true,  // nothing named
	}
	for path, want := range cases {
		if got := volumeMounted(path); got != want {
			t.Errorf("volumeMounted(%q) = %v, want %v", path, got, want)
		}
	}
}

// volumeName is what both guards share, so its edges are pinned once.
func TestVolumeNameEdges(t *testing.T) {
	old := volumesDir
	volumesDir = "/Volumes"
	defer func() { volumesDir = old }()

	cases := map[string]string{
		"":                          "",
		"/Users/x":                  "",
		"/Volumes":                  "", // no trailing slash: not under the dir
		"/Volumes/":                 "",
		"/Volumes/disk":             "disk",
		"/Volumes/disk/":            "disk",
		"/Volumes/disk/a/b.pdf":     "disk",
		"/Volumes/with space/a.pdf": "with space",
	}
	for path, want := range cases {
		if got := volumeName(path); got != want {
			t.Errorf("volumeName(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestUnmountedVolume(t *testing.T) {
	cases := map[string]string{
		"/Volumes/no-such-volume-4711/a/b.pdf": "no-such-volume-4711",
		"/Users/someone/doc.pdf":               "",
		"/Volumes/":                            "",
		"":                                     "",
	}
	for p, want := range cases {
		if got := unmountedVolume(p); got != want {
			t.Errorf("unmountedVolume(%q) = %q, want %q", p, got, want)
		}
	}
	if volumeOf("/Volumes/lightning/x") != "/Volumes/lightning" || volumeOf("/Users/x") != "/" {
		t.Error("volumeOf")
	}
}

// Time Machine copies keep a file's name and id, so a hit there is a backup,
// never the file that went missing.
func TestTimeMachineCopyIsABackup(t *testing.T) {
	for _, p := range []string{
		"/Volumes/Backup/Backups.backupdb/Mac/2026/Users/me/rechnung.pdf",
		"/Volumes/.timemachine/abc/2026/Data/Users/me/rechnung.pdf",
	} {
		if trashOrBackup(p) != "in a Time Machine backup" {
			t.Errorf("%s is not seen as a backup", p)
		}
	}
}

// Unison moves what a sync replaced into its backup folder by rename.
func TestUnisonBackupIsABackup(t *testing.T) {
	t.Setenv("UNISON", "")
	for _, p := range []string{
		"/Users/me/Library/Application Support/Unison/backup/Notes/a.md",
		"/Users/me/.unison/backup/Notes/a.md",
	} {
		if trashOrBackup(p) != "in Unison's backup" {
			t.Errorf("%s is not seen as a backup", p)
		}
	}
	if trashOrBackup("/Users/me/Notes/Unison/backup.md") != "" {
		t.Error("a note named after Unison was taken for a backup")
	}
	t.Setenv("UNISON", "/Volumes/data/unison")
	if trashOrBackup("/Volumes/data/unison/backup/Notes/a.md") != "in Unison's backup" {
		t.Error("$UNISON/backup is not seen as a backup")
	}
}

// A record whose file sits on a volume that is not mounted is not judged:
// audit names it apart and does not send it to repair, nor exit 1 for it.
func TestAuditLeavesAnAbsentVolumeUnjudged(t *testing.T) {
	anchor := engineBin(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := volumesDir
	volumesDir = root
	defer func() { volumesDir = old }()
	vol := filepath.Join(root, "Platte")
	if err := os.MkdirAll(vol, 0755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(vol, "x.txt")
	writeFile(t, f, "x")
	notes := seedNotes(t)
	env := addEnv(t, notes, anchor)
	if _, e, code := runGoAdd(t, env, f, "--binder", "Akte"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	// the volume goes away
	if err := os.RemoveAll(vol); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := runGoAudit(t, env)
	if !strings.Contains(out, "ON AN ABSENT VOLUME (1)") || strings.Contains(out, "BROKEN BOOKMARK") || code != 0 {
		t.Errorf("exit %d, want 0 with the file on an absent volume:\n%s%s", code, out, errOut)
	}
}

// repair says why it asks: a hit by name, several files with the id, or the
// one file with the id on another volume than the bookmark recorded.
func TestConfirmReason(t *testing.T) {
	for _, c := range []struct {
		byID       bool
		candidates []string
		lastPath   string
		want       string
	}{
		{false, []string{"/Volumes/docs/a.pdf"}, "/Users/me/a.pdf", "1 file(s) with the same name, none with the id"},
		{true, []string{"/Volumes/docs/a.pdf", "/Volumes/copy/a.pdf"}, "/Users/me/a.pdf", "2 files carry the id"},
		{true, []string{"/Volumes/docs/a.pdf"}, "/Users/me/Downloads/a.pdf", "Found by id on /Volumes/docs, but the file was on the startup volume"},
		{true, []string{"/Users/me/a.pdf"}, "/Volumes/docs/a.pdf", "Found by id on the startup volume, but the file was on /Volumes/docs"},
	} {
		if got := confirmReason(c.byID, c.candidates, c.lastPath); got != c.want {
			t.Errorf("confirmReason(%v, %v, %q) = %q, want %q", c.byID, c.candidates, c.lastPath, got, c.want)
		}
	}
}

// refresh: with its volume away, a bookmark that does not resolve says
// nothing about the file. It is listed apart and is no failure.
func TestRefreshLeavesAnAbsentVolumeUnjudged(t *testing.T) {
	anchor := engineBin(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := volumesDir
	volumesDir = root
	defer func() { volumesDir = old }()
	vol := filepath.Join(root, "Platte")
	if err := os.MkdirAll(vol, 0755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(vol, "x.txt")
	writeFile(t, f, "x")
	notes := seedNotes(t)
	env := addEnv(t, notes, anchor)
	if _, e, code := runGoAdd(t, env, f, "--binder", "Akte"); code != 0 {
		t.Fatalf("add: %d %s", code, e)
	}
	if err := os.RemoveAll(vol); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := runGoRefresh(t, env)
	if !strings.Contains(out, "On an absent volume (1)") || strings.Contains(out, "Broken") || code != 0 {
		t.Errorf("exit %d, want 0 with the file on an absent volume:\n%s%s", code, out, errOut)
	}
}
