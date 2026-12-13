package main

import (
	"github.com/rhsev/fileregister/v2/internal/index"

	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runGoAudit(t *testing.T, env []string, args ...string) (string, string, int) {
	t.Helper()
	restore := setEnv(t, env)
	defer restore()
	index.ResetEngine()

	outR, outW, _ := os.Pipe()
	errR, errW, _ := os.Pipe()
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW

	code := cmdAudit(args)

	index.ResetEngine()
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr

	var ob, eb bytes.Buffer
	_, _ = io.Copy(&ob, outR)
	_, _ = io.Copy(&eb, errR)
	return ob.String(), eb.String(), code
}

func auditEnv(t *testing.T, notes, home, anchor string) []string {
	t.Helper()
	env := filterEnv(os.Environ(), "GRUBBER_SET")
	for _, k := range []string{"GRUBBER_NOTES", "HOME", "FILEANCHOR", "REGISTER_BINDER"} {
		env = filterEnv(env, k)
	}
	return append(env, "GRUBBER_NOTES="+notes, "HOME="+home, "FILEANCHOR="+anchor)
}

// setupAuditConsistent creates a bookmarked file record in two binders, both
// stamped, plus a URL record, so audit reports everything consistent (no paths
// in the output) and counts two records, not three memberships.
func setupAuditConsistent(t *testing.T, anchor string) (notes, home string) {
	home = t.TempDir()
	notes = t.TempDir()
	if err := os.MkdirAll(filepath.Join(notes, "collections"), 0755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(f, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(f)

	blob := engineSave(t, anchor, real)
	share := filepath.Join(home, ".local", "share", "fileregister")
	if err := os.MkdirAll(share, 0755); err != nil {
		t.Fatal(err)
	}
	dbJSON, _ := json.Marshal(map[string]string{"810000001": blob})
	writeFile(t, filepath.Join(share, "bookmarks.json"), string(dbJSON))

	engineExec(t, anchor,
		`{"op":"set_meta","path":"`+real+`","key":"id","value":"810000001","mode":"add"}`,
		`{"op":"set_meta","path":"`+real+`","key":"groups","value":"AudBndOne","mode":"add"}`,
		`{"op":"set_meta","path":"`+real+`","key":"groups","value":"AudBndThree","mode":"add"}`,
		`{"op":"set_meta","path":"`+real+`","key":"sync","value":"810000001","mode":"set"}`,
		`{"op":"tag","path":"`+real+`","value":"★"}`)

	writeFile(t, filepath.Join(notes, "collections", "inbox.jsonl"),
		`{"type":"ref","id":"810000001","binder":["AudBndOne","AudBndThree"],"filename":"doc.txt"}`+"\n"+
			`{"type":"ref","id":"810000002","binder":["AudBndTwo"],"url":"x-devonthink-item://AUD","filename":"u.md"}`+"\n")
	return notes, home
}

func TestAudit(t *testing.T) {
	anchor := engineBin(t)

	// consistent: bookmarked + group-stamped file + URL record → all consistent (path-free).
	cN, cH := setupAuditConsistent(t, anchor)
	cOut, cErr, cCode := runGoAudit(t, auditEnv(t, cN, cH, anchor))
	assertGolden(t, "audit_consistent", cliResult(cOut, cErr, cCode))

	// broken: unresolvable bookmark → BROKEN BOOKMARK (normalize the notes dir).
	bN, bH := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(bN, "collections"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bN, "collections", "inbox.jsonl"),
		`{"type":"ref","id":"999999999","binder":["AudBroken"],"filename":"z.txt"}`+"\n")
	if err := os.MkdirAll(filepath.Join(bH, ".local", "share", "fileregister"), 0755); err != nil {
		t.Fatal(err)
	}
	dead, _ := json.Marshal(map[string]string{"999999999": deadBlob(t, anchor, bH)})
	writeFile(t, filepath.Join(bH, ".local", "share", "fileregister", "bookmarks.json"), string(dead))
	bOut, bErr, bCode := runGoAudit(t, auditEnv(t, bN, bH, anchor))
	realH, _ := filepath.EvalSymlinks(bH)
	repl := map[string]string{bN: "<NOTES>", realH: "<HOME>"}
	assertGolden(t, "audit_broken", cliResult(norm(bOut, repl), norm(bErr, repl), bCode))

	// empty index.
	eN := t.TempDir()
	if err := os.MkdirAll(filepath.Join(eN, "collections"), 0755); err != nil {
		t.Fatal(err)
	}
	eOut, eErr, eCode := runGoAudit(t, auditEnv(t, eN, t.TempDir(), anchor))
	assertGolden(t, "audit_empty", cliResult(eOut, eErr, eCode))
}

// A file that lost the id Spotlight searches (iCloud strips it) is reported,
// and audit exits 1 so a monitor sees it; refresh is the remedy it names.
func TestAuditReportsMissingID(t *testing.T) {
	anchor := engineBin(t)
	notes, home := setupAuditConsistent(t, anchor)
	env := auditEnv(t, notes, home, anchor)
	restore := setEnv(t, env)
	path, _ := index.BookmarkGet("810000001")
	restore()
	if path == "" {
		t.Fatal("fixture bookmark does not resolve")
	}
	if out, err := stripIDAttr(path); err != nil {
		t.Fatalf("strip id: %v %s", err, out)
	}
	out, _, code := runGoAudit(t, env)
	if code != 1 || !strings.Contains(out, "MISSING ID (1)") || !strings.Contains(out, "missing: "+idLayerName) {
		t.Errorf("exit %d, want 1 with MISSING ID:\n%s", code, out)
	}
}
