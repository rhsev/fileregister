package main

// Fuzz targets for what the commands read that register did not write itself
// or that a user edits by hand: containers, paths out of a manifest, notes,
// the frontmatter, values that become YAML, the list of backup places, the
// grubber config, sort keys and the lines `register write` gets on stdin.
// Each checks a property, not only that nothing panics. Every file lies in
// the target's own temp folder, HOME is the throwaway folder TestMain sets,
// and neither the engine nor grubber is started.
//
// An input that shows a known finding is kept in testdata/fuzz and passes with
// a "known finding, not checked" line in the log. It is not skipped with
// t.Skip: the CI job fails on any skipped test.
//
//	go test ./cmd/register -run '^$' -fuzz FuzzExtractContainer -fuzztime 60s -fuzzminimizetime 5s

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/rhsev/fileregister/v2/internal/index"
	"github.com/rhsev/grubber/entry"
)

// noteSeeds are notes as the commands write them (the golden files) and a
// few forms a hand or another program leaves.
func noteSeeds(f *testing.F) []string {
	f.Helper()
	seeds := []string{
		"### a.pdf\n```yaml\ntype: ref\nid: '100000001'\nbinder: Akte\n```\n",
		"---\nalbum: Reise\ntags: [a, b]\n---\n\n### a.pdf\n```yaml\ntype: ref\nid: 100000001\nbinder: Akte\nplace: |\n  id: 7\n  binder: Akte\n```\nprose\n",
		"\xef\xbb\xbf---\r\nalbum: x\r\n---\r\n\r\n```yaml\r\ntype: ref\r\nid: a\r\nbinder: Pa\u0308sse\r\n```\r\n",
		"  ```yaml\n  type: ref\n  id: 1\n  binder: Akte\n  ```\n```yaml\ntype: note\n```\n```yaml\n: broken\nid: 2\ntype: ref\nbinder: Akte\n```",
		"```yaml\ntype: ref\nid: 3\nbinder: Akte\nbinder: Neu\n```\n\n```\ncode\n```\n",
		"```yaml\ntype: ref\nid:\n  - 4\nbinder:\n  - Akte\n```\n",
		"---\nalbum:\n  - a\n\n  - b\nalbum: second\n---\nbody",
		"---\n---\n",
		"",
	}
	golden, err := filepath.Glob(filepath.Join("testdata", "*.md.golden"))
	if err != nil {
		f.Fatal(err)
	}
	for _, g := range golden {
		data, err := os.ReadFile(g)
		if err != nil {
			f.Fatal(err)
		}
		seeds = append(seeds, string(data))
	}
	return seeds
}

// fuzzNote puts data at the one note a target works on.
func fuzzNote(t *testing.T, dir string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, "note.md")
	// A journal an earlier input left would stop every later write.
	if err := os.Remove(index.JournalPath(path)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func fuzzRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// validNewBinder is a name the commands accept for a new binder and that a
// note can hold as it is.
func validNewBinder(name string) bool {
	return name != "" && utf8.ValidString(name) && index.BinderNameProblem(name) == ""
}

// outside returns the text of a note that is in no data block.
func outside(content string) string {
	var b strings.Builder
	last := 0
	for _, blk := range mdBlocks(content) {
		b.WriteString(content[last:blk.start])
		b.WriteString("\x00")
		last = blk.end
	}
	b.WriteString(content[last:])
	return b.String()
}

// refBlocks returns the fields of every ref block, in document order, each
// with the block's own text under "_text".
func refBlocks(content string) []map[string]any {
	return blocksOfType(content, "ref")
}

// blocksOfType does the same for the blocks of one type.
func blocksOfType(content, typ string) []map[string]any {
	var out []map[string]any
	for _, blk := range mdBlocks(content) {
		if f := blockFields(blk.body); f != nil {
			if t, _ := f["type"].(string); t == typ {
				f["_text"] = content[blk.start:blk.end]
				out = append(out, f)
			}
		}
	}
	return out
}

// --- containers and paths -----------------------------------------------------

// tarOf builds a gzip tar from headers the fuzzer chose.
func tarOf(t *testing.T, entries []tar.Header, body []byte) ([]byte, bool) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h := h
		h.Mode = 0644
		h.Format = tar.FormatPAX
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(&h); err != nil {
			return nil, false // a name tar itself cannot hold
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), true
}

// checkExtract unpacks tgz into a fresh folder and checks that nothing was
// written outside it, that nothing but regular files and folders was made,
// and that every file reported lies below the destination.
func checkExtract(t *testing.T, tgz []byte) {
	t.Helper()
	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	container := filepath.Join(root, "c.tgz")
	canary := filepath.Join(root, "outside.txt")
	for p, data := range map[string][]byte{container: tgz, canary: []byte("canary")} {
		if err := os.WriteFile(p, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(dest, 0755); err != nil {
		t.Fatal(err)
	}
	top, files, err := extractContainer(container, dest, nil)
	werr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root || p == dest || p == container || p == canary {
			return nil
		}
		if !strings.HasPrefix(p, dest+string(filepath.Separator)) {
			t.Fatalf("written outside the destination: %s", p)
		}
		if !d.Type().IsRegular() && !d.IsDir() {
			t.Fatalf("%s is neither a file nor a folder: %v", p, d.Type())
		}
		return nil
	})
	if werr != nil {
		t.Fatal(werr)
	}
	if got := fuzzRead(t, canary); string(got) != "canary" {
		t.Fatalf("a file beside the destination was changed")
	}
	for name, e := range files {
		if !strings.HasPrefix(e.path, dest+string(filepath.Separator)) {
			t.Fatalf("entry %q is reported at %s, outside the destination", name, e.path)
		}
		if fi, serr := os.Lstat(e.path); serr != nil || !fi.Mode().IsRegular() {
			t.Fatalf("entry %q is reported at %s, which is no file there: %v", name, e.path, serr)
		}
	}
	if err == nil && (top == "" || strings.ContainsAny(top, "/") || top == "..") {
		t.Fatalf("top folder %q", top)
	}
}

// A container made of any names and entry kinds is unpacked below its
// destination or refused: no entry leaves it, and no link or device is made.
func FuzzExtractContainer(f *testing.F) {
	f.Add("top/files/a.txt", "top/index/inbox.jsonl", "", byte(0), byte(0), []byte("x"))
	f.Add("top/../../outside.txt", "top/a", "", byte(0), byte(0), []byte("x"))
	f.Add("/etc/passwd-x", "top/a", "", byte(0), byte(0), []byte("x"))
	f.Add("top/link", "top/link/outside.txt", "../..", byte(2), byte(0), []byte("x"))
	f.Add("top/hard", "top/b", "../outside.txt", byte(3), byte(0), []byte("x"))
	f.Add("top/a/./b/../c", "other/a", "", byte(0), byte(0), []byte(""))
	f.Add("top/Pa\u0308sse.pdf", "top/Pässe.pdf", "", byte(0), byte(0), []byte("x"))
	f.Add("top/a\\..\\b", "top/a\nb", "", byte(0), byte(1), []byte("x"))
	f.Add("./top/a", "top/a", "", byte(0), byte(0), []byte("x"))
	kinds := []byte{tar.TypeReg, tar.TypeDir, tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeFifo}
	f.Fuzz(func(t *testing.T, name1, name2, link string, kind1, kind2 byte, body []byte) {
		tgz, ok := tarOf(t, []tar.Header{
			{Name: name1, Typeflag: kinds[int(kind1)%len(kinds)], Linkname: link},
			{Name: name2, Typeflag: kinds[int(kind2)%len(kinds)], Linkname: link},
		}, body)
		if !ok {
			return
		}
		checkExtract(t, tgz)
	})
}

// The same for any bytes given as a container, among them a container as
// snapshot writes it.
func FuzzExtractContainerBytes(f *testing.F) {
	dir := f.TempDir()
	out := filepath.Join(dir, "seed.tgz")
	tw, err := newTarWriter(out, "snapshot")
	if err != nil {
		f.Fatal(err)
	}
	for name, data := range map[string]string{
		"index/inbox.jsonl": `{"type":"ref","id":"1","binder":["Akte"]}` + "\n",
		"files.jsonl":       `{"id":"1","base":"home","path":"Ablage/a.pdf"}` + "\n",
		"notes/a.md":        "# a\n",
		"snapshot.json":     "{}\n",
	} {
		if err := tw.bytes(name, []byte(data)); err != nil {
			f.Fatal(err)
		}
	}
	if err := tw.close(); err != nil {
		f.Fatal(err)
	}
	seed, err := os.ReadFile(out)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add(seed[:len(seed)/2])
	f.Add([]byte("not gzip"))
	f.Add([]byte{0x1f, 0x8b})
	f.Fuzz(func(t *testing.T, tgz []byte) {
		checkExtract(t, tgz)
	})
}

// A path out of a manifest lands below the root of its base or is refused,
// and a staged file that is accepted is a regular file inside the container.
func FuzzPlacementPath(f *testing.F) {
	for _, rel := range []string{"Ablage/a.pdf", "../a", "a/../../b", "/etc/passwd", "a/./b", "", ".", "..", "a\x00b", "Pa\u0308sse/x", "a\\..\\b", "link/x", "flink", "sub/../a.txt", "a//b/", "~/x"} {
		for _, base := range []string{"notes", "home", "system", "volume:Daten", "volume:..", "volume:", "volume:a/b", "other"} {
			f.Add(base, rel)
		}
	}
	// One fixture for the whole target: a container folder with two files, a
	// link to a folder outside and a link to a file outside.
	root := f.TempDir()
	inner := filepath.Join(root, "inner")
	away := filepath.Join(root, "away")
	for _, d := range []string{filepath.Join(inner, "sub"), away} {
		if err := os.MkdirAll(d, 0755); err != nil {
			f.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(inner, "a.txt"), filepath.Join(inner, "sub", "b.txt"), filepath.Join(away, "x")} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			f.Fatal(err)
		}
	}
	if err := os.Symlink(away, filepath.Join(inner, "link")); err != nil {
		f.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(away, "x"), filepath.Join(inner, "flink")); err != nil {
		f.Fatal(err)
	}
	innerReal, err := filepath.EvalSymlinks(inner)
	if err != nil {
		f.Fatal(err)
	}
	below := func(p, dir string) bool {
		r, err := filepath.Rel(dir, p)
		return err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
	}
	f.Fuzz(func(t *testing.T, base, rel string) {
		pl := &placement{notesDir: filepath.Join(root, "notes"), into: filepath.Join(root, "into")}
		target, why := pl.target(base, rel)
		if why == "" {
			r, rwhy := pl.root(base)
			if rwhy != "" {
				t.Fatalf("target %q for base %q, which has no root: %s", target, base, rwhy)
			}
			if !below(target, r) {
				t.Fatalf("base %q, path %q lands at %s, not below %s", base, rel, target, r)
			}
			if !below(r, root) && r != filepath.Join(root, "notes") && r != filepath.Join(root, "into") {
				t.Fatalf("base %q has its root at %s, outside --into", base, r)
			}
		} else if target != "" {
			t.Fatalf("a refused path (%s) still has a target %q", why, target)
		}
		if joined, ok := containedJoin(root, rel); ok && joined != filepath.Clean(root) && !below(joined, root) {
			t.Fatalf("containedJoin(%q) = %s, not below %s", rel, joined, root)
		}
		if src, why := stagedFile(inner, rel); why == "" {
			real, err := filepath.EvalSymlinks(src)
			if err != nil || !below(real, innerReal) {
				t.Fatalf("staged file %q is taken from %s (%s), outside the container", rel, src, real)
			}
			if fi, err := os.Lstat(src); err != nil || !fi.Mode().IsRegular() {
				t.Fatalf("staged file %q at %s is no regular file", rel, src)
			}
		}
	})
}

// The note of a binder lies in collections/ whatever the binder is called.
func FuzzBinderNoteName(f *testing.F) {
	for _, s := range []string{"Akte", "a/b", "..", "../../x", "a\\b", "a\x00b", "a\nb", " a ", "Pa\u0308sse", "", ".", strings.Repeat("ä", 127)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, binder string) {
		notes := filepath.Join(string(filepath.Separator), "n")
		p := defaultPromoteTarget(notes, binder)
		if filepath.Dir(p) != filepath.Join(notes, "collections") {
			t.Fatalf("the note of binder %q is %s, outside collections/", binder, p)
		}
		base := filepath.Base(p)
		if !strings.HasPrefix(base, "binder_") || !strings.HasSuffix(base, ".md") {
			t.Fatalf("the note of binder %q is called %q", binder, base)
		}
		if strings.IndexFunc(base, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '/' || r == '\\' }) >= 0 {
			t.Fatalf("the note of binder %q is called %q", binder, base)
		}
		if validNewBinder(binder) && len(base) > 255 {
			t.Fatalf("binder %q is accepted, and its note name has %d bytes", binder, len(base))
		}
	})
}

// --- notes ----------------------------------------------------------------------

// A value written into a note stays on its line and is read back as the same
// text, by YAML and by grubber's reader of a block.
func FuzzYAMLScalar(f *testing.F) {
	for _, s := range []string{"Akte", "", "2024_05", "0x1F", "true", "~", "a: b", "a #b", "- a", "it's", `"q"`, "a\nb", "a\tb", " a ", "a\u2028b", "\ufeffa", "Pa\u0308sse", "1e3", ".5", "@a", "%a", "a\\b", "\x00", "\x7f", "\u0085", "'", "''", ": ", "#", "|", ">", "!!str a", "&a", "*a", "[a]", "{a}", "a,b", "a:", "null", "NO", "\U0001F600", strings.Repeat("a b ", 60)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			_ = yamlScalar(s) // no text to compare with: YAML has no such string
			return
		}
		line := yamlLine("k", s)
		if strings.ContainsAny(line, "\n\r\u2028\u2029\u0085") {
			t.Fatalf("%q is written over more than one line: %q", s, line)
		}
		if !yamlReadsBack(yamlScalar(s), s) {
			t.Fatalf("%q is written as %s and does not read back", s, yamlScalar(s))
		}
		fields := blockFields("type: ref\n" + line + "\nbinder: Akte")
		if got, ok := fields["k"].(string); !ok || got != s {
			t.Fatalf("%q is written as %q and grubber reads %#v", s, line, fields["k"])
		}
		if fields["type"] != "ref" || fields["binder"] != "Akte" {
			t.Fatalf("%q written as %q changes the fields beside it: %v", s, line, fields)
		}
		h := headingText(s)
		if strings.IndexFunc(h, unicode.IsControl) >= 0 || utf8.RuneCountInString(h) != utf8.RuneCountInString(s) {
			t.Fatalf("heading of %q is %q", s, h)
		}
	})
}

// A note that is read and written back is the same note: a second read gives
// the same text and form, a second write the same bytes, and a note with one
// kind of line ending and no stray carriage return is not changed at all.
func FuzzReadWriteNote(f *testing.F) {
	for _, s := range noteSeeds(f) {
		f.Add([]byte(s))
	}
	f.Add([]byte("a\r\nb\nc\n"))
	f.Add([]byte("a\r\r\nb\n"))
	f.Add([]byte("\xef\xbb\xbf\xef\xbb\xbfa"))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		path := fuzzNote(t, dir, data)
		content, style, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeNote(path, content, style); err != nil {
			t.Fatal(err)
		}
		first := fuzzRead(t, path)
		plain := strings.TrimPrefix(string(data), utf8BOM)
		crlf := strings.Count(plain, "\r\n")
		if crlf == 0 || (crlf == strings.Count(plain, "\n") && crlf == strings.Count(plain, "\r")) {
			if !bytes.Equal(first, data) {
				t.Fatalf("a note with one kind of line ending was changed:\n%q\n%q", data, first)
			}
		}
		content2, style2, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if content2 != content || style2 != style {
			t.Fatalf("the written note reads differently:\n%q %+v\n%q %+v", content, style, content2, style2)
		}
		if err := writeNote(path, content2, style2); err != nil {
			t.Fatal(err)
		}
		if second := fuzzRead(t, path); !bytes.Equal(first, second) {
			t.Fatalf("a second write changed the note:\n%q\n%q", first, second)
		}
	})
}

// The blocks of a note lie in it in order and without overlap, a block that
// is put back as it was leaves the note byte for byte, and a block taken
// apart at its fences goes together again.
func FuzzNoteBlocks(f *testing.F) {
	for _, s := range noteSeeds(f) {
		f.Add(s)
	}
	f.Add("```yaml\n```")
	f.Add("```yaml\n\n```\n```yaml")
	f.Add("---\na: |\n  ```yaml\n  x: 1\n  ```\n---\n```yaml\nb: 2\n```")
	f.Fuzz(func(t *testing.T, raw string) {
		content := strings.ReplaceAll(raw, "\r\n", "\n") // as readNote hands it over
		blocks := mdBlocks(content)
		last := 0
		for _, b := range blocks {
			if b.start < last || b.end <= b.start || b.end > len(content) {
				t.Fatalf("block %d..%d after %d in a note of %d bytes", b.start, b.end, last, len(content))
			}
			last = b.end
			text := content[b.start:b.end]
			open, body, closing := splitFence(text)
			if body != b.body {
				t.Fatalf("block %q: body %q by its lines, %q by its fences", text, b.body, body)
			}
			if !entry.IsDataOpen(strings.TrimSuffix(open, "\n")) || !entry.IsDataClose(closing) {
				t.Fatalf("block %q has the fences %q and %q", text, open, closing)
			}
			// A block without a line between its fences holds no record, and
			// no editor puts one back.
			if got := refence(canonBlock(body), open, closing); body != "" && got != text {
				t.Fatalf("block %q goes together again as %q", text, got)
			}
		}
		if got := mdReplaceBlocks(content, func(b string) string { return b }); got != content {
			t.Fatalf("putting every block back changed the note:\n%q\n%q", content, got)
		}
		if fm := frontmatterLen(content); fm < 0 || fm > len(content) || (fm > 0 && !strings.HasPrefix(content, "---\n")) {
			t.Fatalf("frontmatter of %d bytes in %q", fm, content)
		}
	})
}

// Renaming a binder in a note: a block of the old binder is in the new one
// afterwards, or it is left exactly as it was (the command says so and names
// the block). A second run changes nothing, and the text outside the blocks
// and every other block stay as they were.
func FuzzNoteRenameBinder(f *testing.F) {
	for _, s := range noteSeeds(f) {
		f.Add([]byte(s), "Akte", "Neu")
		f.Add([]byte(s), "Pässe", "it's: a #b")
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte, oldName, newName string) {
		if !validNewBinder(newName) {
			return
		}
		path := fuzzNote(t, dir, data)
		before, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		n, err := mdRenameBinder(path, oldName, newName)
		if err != nil {
			t.Fatal(err)
		}
		first := fuzzRead(t, path)
		if n == 0 && !bytes.Equal(first, data) {
			t.Fatalf("no change reported, but the note changed:\n%q\n%q", data, first)
		}
		after, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if outside(before) != outside(after) {
			t.Fatalf("the text outside the blocks changed:\n%q\n%q", before, after)
		}
		was, is := refBlocks(before), refBlocks(after)
		if len(was) != len(is) {
			t.Fatalf("%d ref blocks before the rename, %d after:\n%q\n%q", len(was), len(is), before, after)
		}
		for i := range was {
			wasOld := index.SameBinder(index.AsString(was[i]["binder"]), oldName)
			got := index.AsString(is[i]["binder"])
			switch {
			case wasOld && !index.SameBinder(got, newName) && is[i]["_text"] != was[i]["_text"]:
				t.Fatalf("block %d was in %q, is in %q after the rename to %q, and was changed:\n%q\n%q", i, oldName, got, newName, before, after)
			case !wasOld && is[i]["_text"] != was[i]["_text"]:
				t.Fatalf("block %d was not in %q and was changed:\n%q\n%q", i, oldName, before, after)
			}
			if index.AsString(was[i]["id"]) != index.AsString(is[i]["id"]) {
				t.Fatalf("block %d changed its id:\n%q\n%q", i, before, after)
			}
		}
		n2, err := mdRenameBinder(path, oldName, newName)
		if err != nil {
			t.Fatal(err)
		}
		if second := fuzzRead(t, path); n2 != 0 || !bytes.Equal(first, second) {
			t.Fatalf("a second rename changed %d block(s):\n%q\n%q", n2, first, second)
		}
	})
}

// Renaming the binder of an ordering config: a block that changes reads as
// the same config under the new name, every other block and the text around
// them stay, and a second run changes nothing.
func FuzzNoteRenameOrderingBinder(f *testing.F) {
	seeds := append(noteSeeds(f),
		"### · Ord (ordering)\n```yaml\ntype: ordering\nbinder: Akte\nrule: name\n```\n",
		"```yaml\ntype: ordering\nbinder:0\nrule: name\nbinder: Akte\n```\n",
		"```yaml\ntype: ordering\nbinder:\n  - Akte\norder:\n  - 1\n  - 2\n```\n```yaml\ntype: ref\nid: 1\nbinder: Akte\n```\n",
		"  ```yaml\r\n  type: ordering\r\n  binder: Pa\u0308sse\r\n  rule: |\r\n    binder: Akte\r\n  ```\r\n",
	)
	for _, s := range seeds {
		f.Add([]byte(s), "Akte", "Neu")
		f.Add([]byte(s), "Pässe", "it's: a #b")
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte, oldName, newName string) {
		if !validNewBinder(newName) {
			return
		}
		path := fuzzNote(t, dir, data)
		before, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		n, err := mdRenameOrderingBinder(path, oldName, newName)
		if err != nil {
			t.Fatal(err)
		}
		first := fuzzRead(t, path)
		if n == 0 && !bytes.Equal(first, data) {
			t.Fatalf("no change reported, but the note changed:\n%q\n%q", data, first)
		}
		after, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if outside(before) != outside(after) {
			t.Fatalf("the text outside the blocks changed:\n%q\n%q", before, after)
		}
		if was, is := refBlocks(before), refBlocks(after); !reflect.DeepEqual(was, is) {
			t.Fatalf("a ref block changed:\n%q\n%q", before, after)
		}
		was, is := blocksOfType(before, "ordering"), blocksOfType(after, "ordering")
		if len(was) != len(is) {
			t.Fatalf("%d ordering blocks before the rename, %d after:\n%q\n%q", len(was), len(is), before, after)
		}
		changed := 0
		for i := range was {
			if is[i]["_text"] == was[i]["_text"] {
				continue
			}
			changed++
			if !index.SameBinder(index.AsString(was[i]["binder"]), oldName) {
				t.Fatalf("block %d was not in %q and was changed:\n%q\n%q", i, oldName, before, after)
			}
			if got := index.AsString(is[i]["binder"]); !index.SameBinder(got, newName) {
				t.Fatalf("block %d was changed and is in %q, not %q:\n%q\n%q", i, got, newName, before, after)
			}
			for _, m := range []map[string]any{was[i], is[i]} {
				delete(m, "binder")
				delete(m, "_text")
			}
			if !reflect.DeepEqual(was[i], is[i]) {
				t.Fatalf("block %d changed a field other than its binder:\n%q\n%q", i, before, after)
			}
		}
		if changed != n {
			t.Fatalf("%d block(s) reported, %d changed:\n%q\n%q", n, changed, before, after)
		}
		n2, err := mdRenameOrderingBinder(path, oldName, newName)
		if err != nil {
			t.Fatal(err)
		}
		if second := fuzzRead(t, path); n2 != 0 || !bytes.Equal(first, second) {
			t.Fatalf("a second rename changed %d block(s):\n%q\n%q", n2, first, second)
		}
	})
}

// Forgetting an id in a note: no ref block carries it afterwards, a second
// run changes nothing, and the rest of the note stays.
func FuzzNoteForgetID(f *testing.F) {
	for _, s := range noteSeeds(f) {
		f.Add([]byte(s), "100000001")
		f.Add([]byte(s), "a")
		f.Add([]byte(s), "4")
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte, id string) {
		if id == "" {
			return
		}
		path := fuzzNote(t, dir, data)
		before, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		n, err := mdForgetIDs(path, map[string]bool{id: true})
		if err != nil {
			t.Fatal(err)
		}
		first := fuzzRead(t, path)
		if n == 0 && !bytes.Equal(first, data) {
			t.Fatalf("no change reported, but the note changed:\n%q\n%q", data, first)
		}
		after, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if outside(before) != outside(after) {
			t.Fatalf("the text outside the blocks changed:\n%q\n%q", before, after)
		}
		for _, b := range refBlocks(after) {
			if index.AsString(b["id"]) == id {
				t.Fatalf("a block still carries id %q:\n%q\n%q", id, before, after)
			}
		}
		n2, err := mdForgetIDs(path, map[string]bool{id: true})
		if err != nil {
			t.Fatal(err)
		}
		if second := fuzzRead(t, path); n2 != 0 || !bytes.Equal(first, second) {
			t.Fatalf("a second run changed %d block(s):\n%q\n%q", n2, first, second)
		}
	})
}

// The album title in a note's header: it reads back as it was given, setting
// it again changes nothing, the text below the header stays, and after its
// removal it is gone.
func FuzzFrontmatterField(f *testing.F) {
	for _, s := range noteSeeds(f) {
		f.Add([]byte(s), "Reise 2024")
		f.Add([]byte(s), "it's: a #b\n")
	}
	f.Add([]byte("---\nalbum: |\n  a\n  b\nother: 1\n---\nbody\n"), "x")
	f.Add([]byte("---\nother: 1\n---"), "x")
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte, value string) {
		if !utf8.ValidString(value) {
			return
		}
		path := fuzzNote(t, dir, data)
		before, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		fmBefore := frontmatterLen(before)
		if _, err := upsertFrontmatterField(path, "album", value); err != nil {
			t.Fatal(err)
		}
		first := fuzzRead(t, path)
		after, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		fm := frontmatterLen(after)
		if fm == 0 {
			t.Fatalf("no header after setting the title:\n%q\n%q", before, after)
		}
		body := before[fmBefore:]
		if fmBefore == 0 {
			body = "\n" + before
		}
		if after[fm:] != body {
			t.Fatalf("the text below the header changed:\n%q\n%q", before, after)
		}
		// The title reads back where the header was a mapping before, or
		// there was none. A header that YAML reads as something else holds
		// no fields before or after.
		headerOf := func(fmText string) string {
			return strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(fmText, "---\n"), "---\n"), "---")
		}
		was, wasLenient := entry.Fields([]byte(headerOf(before[:fmBefore])))
		wasMapping := fmBefore == 0 || strings.TrimSpace(headerOf(before[:fmBefore])) == "" || (was != nil && !wasLenient)
		if fields, lenient := entry.Fields([]byte(headerOf(after[:fm]))); wasMapping && !lenient {
			if got, ok := fields["album"].(string); !ok || got != value {
				t.Fatalf("title %q reads back as %#v from\n%q", value, fields["album"], after[:fm])
			}
		}
		if _, err := upsertFrontmatterField(path, "album", value); err != nil {
			t.Fatal(err)
		}
		if second := fuzzRead(t, path); !bytes.Equal(first, second) {
			t.Fatalf("setting the same title again changed the note:\n%q\n%q", first, second)
		}

		what, err := removeFrontmatterField(path, "album")
		if err != nil {
			t.Fatal(err)
		}
		if what != "removed" {
			t.Fatalf("the title just set is %q on removal:\n%q", what, after)
		}
		gone, _, err := readNote(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := frontmatterLen(gone); n > 0 {
			for _, l := range strings.Split(gone[:n], "\n") {
				if keyLine(l, "album", "") {
					t.Fatalf("the title is still in the header after its removal:\n%q", gone)
				}
			}
		}
		if fmBefore == 0 && gone != before {
			t.Fatalf("setting and removing the title changed a note that had no header:\n%q\n%q", before, gone)
		}
		removed := fuzzRead(t, path)
		if what, err := removeFrontmatterField(path, "album"); err != nil || what != "absent" {
			t.Fatalf("a second removal gives %q, %v", what, err)
		}
		if again := fuzzRead(t, path); !bytes.Equal(removed, again) {
			t.Fatalf("a second removal changed the note:\n%q\n%q", removed, again)
		}
	})
}

// --- lists, config, keys, stdin ---------------------------------------------------

// Every line of the list of backup places is a folder below the root of the
// disk or a folder name, never the whole disk and never a pattern that
// matches every path.
func FuzzParseBackups(f *testing.F) {
	f.Add("# places\n/Volumes/Backup\n~/Library/Unison/backup\n.stversions\n\n")
	f.Add("/\n//\n/.\n/a/..\n~\n~/\n")
	f.Add("a/\n/a/\n a \n\t#x\nPa\u0308sse\n..\n.\n")
	f.Add("a\r\nb\r\n")
	f.Fuzz(func(t *testing.T, text string) {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range parseBackups(text) {
			if (len(e.prefixes) == 0) == (e.segment == "") {
				t.Fatalf("entry %q is neither a folder nor a name: %+v", e.line, e)
			}
			for _, p := range e.prefixes {
				if p == "/" || p == "//" || !strings.HasPrefix(p, "/") || !strings.HasSuffix(p, "/") {
					t.Fatalf("entry %q counts every file below %q", e.line, p)
				}
				if p == home+"/" && !strings.HasPrefix(strings.TrimSpace(e.line), "~") && !strings.HasPrefix(e.line, home) {
					t.Fatalf("entry %q names the home folder", e.line)
				}
			}
			if e.segment != "" && (len(e.segment) < 3 || !strings.HasPrefix(e.segment, "/") || !strings.HasSuffix(e.segment, "/")) {
				t.Fatalf("entry %q gives the name %q", e.line, e.segment)
			}
			if strings.ContainsAny(e.line, "\n") {
				t.Fatalf("entry over two lines: %q", e.line)
			}
		}
	})
}

// A grubber config of any content is read or refused, and a set that is read
// has the path the file gives it.
func FuzzGrubberConfig(f *testing.F) {
	f.Add([]byte("sets:\n  mySet:\n    path: ~/notes\n    ext: [.md]\n  other:\n    kind: notes\n"))
	f.Add([]byte("sets: [a, b]\n"))
	f.Add([]byte("sets:\n  a: &x\n    path: /n\n  b: *x\n"))
	f.Add([]byte("sets:\n  a:\n    path: [1, 2]\n"))
	f.Add([]byte("a: &a [*a]\n"))
	f.Add([]byte(""))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadGrubberConfig(path)
		if err != nil {
			return
		}
		again, err := loadGrubberConfig(path)
		if err != nil {
			t.Fatalf("read once, refused the second time: %v", err)
		}
		if len(cfg.Sets) != len(again.Sets) {
			t.Fatalf("%d sets, then %d", len(cfg.Sets), len(again.Sets))
		}
		for name, set := range cfg.Sets {
			if again.Sets[name].Path != set.Path {
				t.Fatalf("set %q has the path %q, then %q", name, set.Path, again.Sets[name].Path)
			}
			if p := expandHome(set.Path); set.Path != "" && !filepath.IsAbs(p) {
				t.Fatalf("set %q: path %q becomes %q, which is not absolute", name, set.Path, p)
			}
		}
	})
}

// A key between two keys lies between them, and the keys a binder gets when
// its order is written out are in that order, each with room before the next.
func FuzzSortKeys(f *testing.F) {
	f.Add("a", "b", uint16(3))
	f.Add("0zr", "101", uint16(600))
	f.Add("", "1", uint16(1))
	f.Add("a", "a1", uint16(36))
	f.Add("zz", "", uint16(1300))
	f.Add("a", "a0", uint16(0))
	isKey := func(k string) bool {
		return strings.IndexFunc(k, func(r rune) bool { return !strings.ContainsRune(sortDigits, r) }) < 0
	}
	f.Fuzz(func(t *testing.T, lower, upper string, n uint16) {
		if len(lower) > 64 || len(upper) > 64 || !isKey(lower) || !isKey(upper) {
			return
		}
		// Keys as register writes them: none ends in 0, since nothing fits
		// between "a" and "a0". The callers check any other pair themselves.
		if (upper == "" || lower < upper) && !strings.HasSuffix(upper, "0") && !strings.HasSuffix(lower, "0") {
			k := sortKeyBetween(lower, upper)
			if !isKey(k) || !keyInRange(k, lower, upper) {
				t.Fatalf("the key between %q and %q is %q", lower, upper, k)
			}
			if strings.HasSuffix(k, "0") {
				t.Fatalf("the key between %q and %q ends in 0: %q", lower, upper, k)
			}
		}
		ids := make([]string, int(n)%2000)
		for i := range ids {
			ids[i] = string(rune('a'+i%26)) + strings.Repeat("x", i/26%7) + "-" + base36Key(i, 4)
		}
		keys := materializeKeys(ids)
		prev := ""
		for _, id := range ids {
			k := keys[id]
			if !isKey(k) || k <= prev || strings.HasSuffix(k, "0") {
				t.Fatalf("%d members: key %q after %q", len(ids), k, prev)
			}
			if between := sortKeyBetween(prev, k); !keyInRange(between, prev, k) {
				t.Fatalf("%d members: nothing fits between %q and %q (%q)", len(ids), prev, k, between)
			}
			prev = k
		}
		if len(keys) != len(ids) {
			t.Fatalf("%d keys for %d members", len(keys), len(ids))
		}
		sorted := append([]string(nil), ids...)
		sort.SliceStable(sorted, func(i, j int) bool { return keys[sorted[i]] < keys[sorted[j]] })
		for i := range ids {
			if sorted[i] != ids[i] {
				t.Fatalf("%d members: sorted by key, %q stands where %q was", len(ids), sorted[i], ids[i])
			}
		}
	})
}

// A line on the stdin of `register write` is queued only as a record the
// writers can take: with an id, a target they write, and a binder name that
// may be one. Any other line gets a status that is one JSON object.
func FuzzWriteParse(f *testing.F) {
	f.Add(`{"type":"ref","id":"1","binder":"Akte","_note_file":"/n/collections/inbox.jsonl"}`)
	f.Add(`{"type":"ref","id":1,"binder":["Akte"],"_note_file":"a.md"}`)
	f.Add(`{"type":"ref","id":"","binder":"a,b","_note_file":"a.MD","aka":"x","tags":["t"]}`)
	f.Add(`{"type":"note","_note_file":"a.txt"}`)
	f.Add(`{"type":"ref","id":"1","_note_file":null}`)
	f.Add(`{"type":"ref","id":"1","binder":" a","_note_file":"../../x.jsonl","_ref_path":"/tmp/a\u0000b"}`)
	f.Add(`not json`)
	f.Fuzz(func(t *testing.T, line string) {
		it := writeParse(line)
		if !it.queued {
			st := index.ParseJSONObject(it.status)
			if st == nil || st["ok"] != false || index.AsString(st["error"]) == "" {
				t.Fatalf("%q is refused with the status %q", line, it.status)
			}
			return
		}
		if it.status != "" {
			t.Fatalf("%q is queued and has a status: %q", line, it.status)
		}
		if !it.rec.Valid() || !writerExtSupported(it.target) {
			t.Fatalf("%q is queued as %+v for %q", line, it.rec, it.target)
		}
		if it.isJSONL != strings.HasSuffix(strings.ToLower(it.target), ".jsonl") {
			t.Fatalf("%q: target %q, jsonl %v", line, it.target, it.isJSONL)
		}
		if it.rec.Binder != "" && index.BinderNameProblem(it.rec.Binder) != "" {
			t.Fatalf("%q is queued with the binder %q", line, it.rec.Binder)
		}
		if _, isList := it.rec.Aka.([]any); it.rec.Aka != nil && !isList {
			if _, isString := it.rec.Aka.(string); isString {
				t.Fatalf("%q is queued with aka as one string: %#v", line, it.rec.Aka)
			}
		}
		// What is queued is written as an index line that reads back.
		out := index.JSONVal(it.rec.IndexRecord())
		back := index.ParseJSONObject(out)
		if back == nil || index.AsString(back["id"]) != it.rec.ID {
			t.Fatalf("%q is queued with id %q, written as %q", line, it.rec.ID, out)
		}
	})
}
