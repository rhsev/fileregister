//go:build !darwin

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// fakeMounts hands the volume functions a mount table and a login name the
// test controls, as volume_guard_test.go does with volumesDir on macOS: the
// real table holds whatever the machine running the test has mounted.
func fakeMounts(t *testing.T, mounts []string, login string) {
	t.Helper()
	oldMounts, oldUser, oldRoots := mountPoints, currentUser, detachableRoots
	mountPoints = func() []string { return mounts }
	currentUser = func() string { return login }
	detachableRoots = []string{"/media", "/run/media", "/mnt"}
	t.Cleanup(func() { mountPoints, currentUser, detachableRoots = oldMounts, oldUser, oldRoots })
}

var testMounts = []string{"/", "/proc", "/run", "/home", "/media/ralf/Backup", "/mnt/data", "/run/media/ralf/USB STICK"}

func TestVolumeOfTakesTheLongestMount(t *testing.T) {
	fakeMounts(t, testMounts, "ralf")
	cases := map[string]string{
		"/home/ralf/a.pdf":            "/home",
		"/etc/hosts":                  "/",
		"/media/ralf/Backup/x/y.pdf":  "/media/ralf/Backup",
		"/media/ralf/Backup":          "/media/ralf/Backup",
		"/media/ralf/BackupOld/x.pdf": "/", // a name that only starts like a mount
		"/run/media/ralf/USB STICK/a": "/run/media/ralf/USB STICK",
		"/run/user/1000/x":            "/run",
	}
	for p, want := range cases {
		if got := volumeOf(p); got != want {
			t.Errorf("volumeOf(%q) = %q, want %q", p, got, want)
		}
	}
}

// The guard decides whether "dead" may be said at all. A file on a disk that
// is not mounted must read as unreachable, never as gone.
func TestVolumeGuardOnLinux(t *testing.T) {
	fakeMounts(t, testMounts, "ralf")
	type want struct {
		name    string
		mounted bool
	}
	cases := map[string]want{
		"":                            {"", true},
		"/home/ralf/a.pdf":            {"", true}, // not a detachable volume
		"/media/ralf/Backup/x.pdf":    {"/media/ralf/Backup", true},
		"/media/ralf/Away/x.pdf":      {"/media/ralf/Away", false}, // udisks layout, not mounted
		"/media/Away/x.pdf":           {"/media/Away", false},      // older layout
		"/mnt/data/x.pdf":             {"/mnt/data", true},
		"/mnt/gone/x/y.pdf":           {"/mnt/gone", false},
		"/run/media/ralf/USB STICK/a": {"/run/media/ralf/USB STICK", true},
		"/run/media/ralf/Other/a":     {"/run/media/ralf/Other", false},
		"/media/":                     {"", true},
		"/media":                      {"", true},
		"/mediafiles/x.pdf":           {"", true}, // only starts like a root
	}
	for p, w := range cases {
		if got := volumeName(p); got != w.name {
			t.Errorf("volumeName(%q) = %q, want %q", p, got, w.name)
		}
		if got := volumeMounted(p); got != w.mounted {
			t.Errorf("volumeMounted(%q) = %v, want %v", p, got, w.mounted)
		}
		wantUnmounted := ""
		if !w.mounted {
			wantUnmounted = w.name
		}
		if got := unmountedVolume(p); got != wantUnmounted {
			t.Errorf("unmountedVolume(%q) = %q, want %q", p, got, wantUnmounted)
		}
	}
}

// A plain folder below a detachable root that holds files is no absent
// volume. An empty one is the mount point of a volume that is away.
func TestAFolderWithFilesIsNoAbsentVolume(t *testing.T) {
	root := t.TempDir()
	fakeMounts(t, []string{"/"}, "ralf")
	detachableRoots = []string{root}
	if err := os.MkdirAll(filepath.Join(root, "data", "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "data", "sub", "kept.pdf"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "stick"), 0755); err != nil {
		t.Fatal(err)
	}

	if got := unmountedVolume(filepath.Join(root, "data", "sub", "gone.pdf")); got != "" {
		t.Errorf("a folder that holds files reads as the absent volume %q", got)
	}
	if got := unmountedVolume(filepath.Join(root, "stick", "gone.pdf")); got != filepath.Join(root, "stick") {
		t.Errorf("an empty mount point = %q, want it named as absent", got)
	}
	if got := unmountedVolume(filepath.Join(root, "never", "gone.pdf")); got != filepath.Join(root, "never") {
		t.Errorf("a missing mount point = %q, want it named as absent", got)
	}
}

func TestTrashOnLinux(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/home/ralf")
	t.Setenv("UNISON", "")
	cases := map[string]string{
		"/home/ralf/.local/share/Trash/files/a.pdf":  "in the Trash",
		"/media/ralf/Backup/.Trash-1000/files/a.pdf": "in the Trash",
		"/media/ralf/Backup/.Trash/1000/files/a.pdf": "in the Trash",
		"/home/ralf/notes/.Trash-notes.md":           "",
		"/home/ralf/doc.pdf":                         "",
		"/home/ralf/.local/share/Trashy/a.pdf":       "",
		"/home/ralf/.unison/backup/notes/a.md":       "in Unison's backup",
	}
	for p, want := range cases {
		if got := trashOrBackup(p); got != want {
			t.Errorf("trashOrBackup(%q) = %q, want %q", p, got, want)
		}
	}
	t.Setenv("XDG_DATA_HOME", "/data/xdg")
	if got := trashOrBackup("/data/xdg/Trash/files/a.pdf"); got != "in the Trash" {
		t.Errorf("XDG_DATA_HOME Trash: %q", got)
	}
}

func TestUnescapeMount(t *testing.T) {
	cases := map[string]string{
		`/run/media/ralf/USB\040STICK`: "/run/media/ralf/USB STICK",
		`/mnt/a\134b`:                  `/mnt/a\b`,
		`/mnt/tab\011x`:                "/mnt/tab\tx",
		"/plain":                       "/plain",
		`/short\04`:                    `/short\04`,
	}
	for in, want := range cases {
		if got := unescapeMount(in); got != want {
			t.Errorf("unescapeMount(%q) = %q, want %q", in, got, want)
		}
	}
}

// The real mount table, read once: whatever else is mounted, / is.
func TestMountPointsReadsTheRealTable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("no /proc/self/mountinfo off Linux")
	}
	for _, m := range mountPoints() {
		if m == "/" {
			return
		}
	}
	t.Error("/ is not in /proc/self/mountinfo as read")
}

func TestLinuxNamesNoMacLayer(t *testing.T) {
	if len(tarCreateArgs) != 0 {
		t.Errorf("tarCreateArgs = %q, want none (GNU tar exits 64 on --no-mac-metadata)", tarCreateArgs)
	}
	if layerName("tags") != "tags attribute" || layerName("itemprojects") != "groups attribute" {
		t.Errorf("layerName: %q, %q", layerName("tags"), layerName("itemprojects"))
	}
	if spotlightAttrs("/x", albumMdlsKeys) != "" {
		t.Error("spotlightAttrs says something without Spotlight")
	}
}

// The test helpers platform_darwin_test.go defines, for Linux: GNU cp drops
// extended attributes unless asked, and there is no xattr tool to rely on.

// copyKeepingAttrs copies a file with its extended attributes.
func copyKeepingAttrs(src, dst string) *exec.Cmd {
	return exec.Command("cp", "--preserve=xattr", src, dst)
}

// stripIDAttr removes the id the engine keeps on a file (fileanchor
// PLATFORMS.md: user.fileanchor.id).
func stripIDAttr(path string) ([]byte, error) {
	return nil, unix.Removexattr(path, "user.fileanchor.id")
}

// clearAttrs removes every user attribute from a file.
func clearAttrs(path string) error {
	buf := make([]byte, 4096)
	n, err := unix.Listxattr(path, buf)
	if err != nil {
		return err
	}
	for _, name := range strings.Split(string(buf[:n]), "\x00") {
		if strings.HasPrefix(name, "user.") {
			if err := unix.Removexattr(path, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// On Linux a decomposed name is another file than its precomposed spelling,
// so add refuses it instead of registering a name nobody types.
func TestAddRefusesADecomposedName(t *testing.T) {
	anchor := engineBin(t)
	notes := seedNotes(t)
	env := addEnv(t, notes, anchor)
	nfd := touchNFD(t, t.TempDir(), "Grüße.md")
	if _, se, code := runGoAdd(t, env, nfd, "--binder", "Akte"); code == 0 || !strings.Contains(se, "decomposed (NFD)") {
		t.Errorf("add of a decomposed name: %d %q", code, se)
	}
	nfc := filepath.Join(t.TempDir(), "Grüße.md")
	writeFile(t, nfc, "x")
	if _, se, code := runGoAdd(t, env, nfc, "--binder", "Akte"); code != 0 {
		t.Errorf("add of the precomposed name: %d %q", code, se)
	}
}

// add refuses a file outside the engine's roots: after a move nothing would
// find it again.
func TestAddRefusesAFileOutsideTheRoots(t *testing.T) {
	anchor := engineBin(t)
	notes := seedNotes(t)
	t.Setenv("FILEANCHOR_ROOTS", filepath.Join(t.TempDir(), "elsewhere"))
	env := addEnv(t, notes, anchor)
	f := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, f, "a")
	if _, se, code := runGoAdd(t, env, f, "--binder", "Akte"); code == 0 || !strings.Contains(se, "outside fileanchor's roots") {
		t.Errorf("add outside the roots: %d %q", code, se)
	}
}

// Without its engine, add says so instead of blaming the roots.
func TestAddNamesAMissingEngine(t *testing.T) {
	notes := seedNotes(t)
	env := addEnv(t, notes, filepath.Join(t.TempDir(), "no-such-fileanchor"))
	f := filepath.Join(t.TempDir(), "a.txt")
	writeFile(t, f, "a")
	_, se, code := runGoAdd(t, env, f, "--binder", "Akte")
	if code == 0 || !strings.Contains(se, "engine is not available") || strings.Contains(se, "outside fileanchor's roots") {
		t.Errorf("add without an engine: %d %q", code, se)
	}
}

// A record whose file sits on a disk that is not mounted is not judged: audit
// names it apart and does not send it to repair, nor exit 1 for it.
func TestAuditLeavesAnAbsentVolumeUnjudged(t *testing.T) {
	anchor := engineBin(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vol := filepath.Join(root, "ralf", "Platte")
	mounted := true
	fakeMounts(t, nil, "ralf")
	detachableRoots = []string{root}
	mountPoints = func() []string {
		if mounted {
			return []string{"/", vol}
		}
		return []string{"/"}
	}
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
	// the disk goes away
	if err := os.RemoveAll(vol); err != nil {
		t.Fatal(err)
	}
	mounted = false

	out, errOut, code := runGoAudit(t, env)
	if !strings.Contains(out, "ON AN ABSENT VOLUME (1)") || strings.Contains(out, "BROKEN BOOKMARK") || code != 0 {
		t.Errorf("exit %d, want 0 with the file on an absent disk:\n%s%s", code, out, errOut)
	}
}
