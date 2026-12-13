//go:build darwin || linux

package index

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// A note's Finder tags and comment live in xattrs on the file; a rewrite
// replaces the file and must carry them over.
func TestAtomicWriteKeepsXattrs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "binder_proj.md")
	if err := os.WriteFile(p, []byte("old\n"), 0644); err != nil {
		t.Fatal(err)
	}
	attrs := map[string]string{
		"com.apple.metadata:_kMDItemUserTags": "bplist-stand-in",
		"com.example.note":                    "keep me",
	}
	if runtime.GOOS == "linux" {
		// Linux keeps a user's attributes in the user. namespace.
		attrs = map[string]string{"user.xdg.tags": "Rot,Blau", "user.example.note": "keep me"}
	}
	for name, value := range attrs {
		if err := unix.Setxattr(p, name, []byte(value), 0); err != nil {
			t.Skipf("filesystem without xattrs: %v", err)
		}
	}

	if err := AtomicWrite(p, []byte("new\n")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != "new\n" {
		t.Fatalf("content = %q", got)
	}
	for name, want := range attrs {
		buf := make([]byte, 256)
		n, err := unix.Getxattr(p, name, buf)
		if err != nil || string(buf[:n]) != want {
			t.Errorf("%s after rewrite: %q, %v; want %q", name, buf[:max(n, 0)], err, want)
		}
	}
}

// The attributes whose loss stops a rewrite are the user's own. The system's
// bookkeeping is copied where the system allows it and does not stop a write.
func TestUsersXattr(t *testing.T) {
	for _, c := range []struct {
		goos, name string
		want       bool
	}{
		{"darwin", "com.apple.metadata:_kMDItemUserTags", true},
		{"darwin", "com.apple.metadata:kMDItemFinderComment", true},
		{"darwin", "com.apple.FinderInfo", true},
		{"darwin", "com.apple.ResourceFork", true},
		{"darwin", "com.fileregister.id#S", true},
		{"darwin", "com.apple.provenance", false},
		{"darwin", "com.apple.macl", false},
		{"darwin", "com.apple.quarantine", false},
		{"linux", "user.xdg.tags", true},
		{"linux", "user.com.fileregister.id", true},
		{"linux", "security.selinux", false},
		{"linux", "system.posix_acl_access", false},
		{"linux", "trusted.overlay.origin", false},
	} {
		if got := usersXattr(c.goos, c.name); got != c.want {
			t.Errorf("usersXattr(%s, %s) = %v, want %v", c.goos, c.name, got, c.want)
		}
	}
}
