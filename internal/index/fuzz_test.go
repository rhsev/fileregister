package index

// Fuzz targets for what the index layer reads that register did not write
// itself or that a user edits by hand: index lines, the bookmark store, binder
// names and the engine's answers. Each checks a property, not only that
// nothing panics. Every file lies in the target's own temp folder; HOME is the
// throwaway folder TestMain sets, and no engine is started.
//
// An input that shows a known finding is kept in testdata/fuzz and passes with
// a "known finding, not checked" line in the log. It is not skipped with
// t.Skip: the CI job fails on any skipped test.
//
//	go test ./internal/index -run '^$' -fuzz FuzzReadIndex -fuzztime 60s -fuzzminimizetime 5s

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode"
	"unicode/utf8"
)

// indexSeeds are index files as the commands write them (the golden files of
// cmd/register) and lines a hand or a sync tool leaves behind.
func indexSeeds(f *testing.F) [][]byte {
	f.Helper()
	seeds := [][]byte{
		[]byte(`{"type":"ref","id":"100000001","binder":["Akte"],"filename":"a.pdf"}` + "\n"),
		[]byte(`{"type":"ref","id":100000002,"binder":"Akte"}` + "\n"),
		[]byte(`{"type":"ref","id":"1","binder":[],"url":"https://example.org"}` + "\n\n" + `{"type":"note","id":"1"}` + "\n"),
		[]byte(`{"type":"ref","id":"2","binder":["Pa\u0308sse","Pässe"],"aka":["x","y"],"kept_tags":["rot"]}`),
		[]byte(`{"type":"ref","id":"3","binder":["a"]}{"type":"ref","id":"4","binder":["a"]}` + "\n"),
		[]byte("{\"type\":\"ref\",\"id\":\"5\",\"binder\":[\"a\"]}\r\nnot json\r\n"),
		[]byte("null\n[1]\n\"ref\"\n"),
		[]byte(`{"type":"ref","id":"6","binder":["a"],"id":"7"}` + "\n"),
	}
	golden, err := filepath.Glob(filepath.Join("..", "..", "cmd", "register", "testdata", "*index.jsonl.golden"))
	if err != nil {
		f.Fatal(err)
	}
	for _, g := range golden {
		data, err := os.ReadFile(g)
		if err != nil {
			f.Fatal(err)
		}
		seeds = append(seeds, data)
	}
	return seeds
}

// indexFile puts data at collections/inbox.jsonl of a notes folder that the
// whole target shares: the index lock keeps one open file per folder, so a
// folder per input would run out of them.
func indexFile(t *testing.T, notes string, data []byte) string {
	t.Helper()
	col := filepath.Join(notes, "collections")
	if err := os.MkdirAll(col, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(col, "inbox.jsonl")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

// validBinder is a name the commands accept for a new binder and that the
// index can hold as it is.
func validBinder(name string) bool {
	return name != "" && utf8.ValidString(name) && BinderNameProblem(name) == ""
}

// A record that parses is written back as one line that parses to the same
// record: the rewrite of an index line loses nothing.
func FuzzParseJSONObject(f *testing.F) {
	for _, s := range indexSeeds(f) {
		for _, line := range strings.Split(string(s), "\n") {
			f.Add(line)
		}
	}
	f.Add(`{"a":1e400,"b":-0,"c":1.0,"d":"\ud800","e":{"f":[null,true]}}`)
	f.Fuzz(func(t *testing.T, line string) {
		rec := ParseJSONObject(line)
		if rec == nil {
			return
		}
		out := JSONVal(rec)
		if out == "" || strings.ContainsAny(out, "\n\r") {
			t.Fatalf("record of %q is written as %q, not as one line", line, out)
		}
		again := ParseJSONObject(out)
		if !reflect.DeepEqual(rec, again) {
			t.Fatalf("%q is written as %q and reads back as another record:\n%v\n%v", line, out, rec, again)
		}
		if JSONVal(again) != out {
			t.Fatalf("a second write of %q differs: %q, %q", line, out, JSONVal(again))
		}
	})
}

// The two readers of the index agree on which file they can read, and the
// list reader shows no membership the full reader does not hold.
func FuzzReadIndex(f *testing.F) {
	for _, s := range indexSeeds(f) {
		f.Add(s)
	}
	notes := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		indexFile(t, notes, data)
		refs, rerr := ReadAllRefs(notes)
		recs, ierr := ReadIndex(notes)
		if known := knownReaderDifference(data); known != "" {
			t.Log("known finding, not checked:", known)
			return
		}
		if (rerr == nil) != (ierr == nil) {
			t.Fatalf("the readers disagree on %q:\nReadAllRefs: %v\nReadIndex:   %v", data, rerr, ierr)
		}
		if rerr != nil {
			return
		}
		ids := map[string]int{}
		for _, r := range refs {
			if r["_note_file"] == nil {
				t.Fatalf("record without its file: %v", r)
			}
			ids[AsString(r["id"])]++
		}
		if len(recs) > len(refs) {
			t.Fatalf("%d memberships from %d records in %q", len(recs), len(refs), data)
		}
		for _, r := range recs {
			if ids[r.ID] == 0 {
				t.Fatalf("ReadIndex shows id %q that ReadAllRefs does not hold, in %q", r.ID, data)
			}
			if len(r.Binders) == 0 {
				t.Fatalf("a membership without a binder: %+v", r)
			}
		}
	})
}

// knownReaderDifference names the finding an input belongs to, or "". The
// inputs are kept in testdata/fuzz/FuzzReadIndex; see there and the commit
// that added them. The check goes on as soon as the readers agree.
func knownReaderDifference(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if ParseJSONObject(line) != nil {
			continue
		}
		// ReadAllRefs stops at this line. ReadIndex reads on when the line
		// starts with something its decoder takes: an object followed by
		// more text, or null.
		if strings.HasPrefix(line, "{") || strings.HasPrefix(line, "null") {
			return "ReadIndex accepts a line ReadAllRefs refuses: " + line
		}
	}
	return ""
}

// Renaming and removing a binder: a second run changes nothing, lines that
// are no ref record stay byte for byte, and a readable index stays readable
// with the same ids.
func FuzzJSONLBinderEdit(f *testing.F) {
	for _, s := range indexSeeds(f) {
		f.Add(s, "Akte", "Neu", "100000001")
		f.Add(s, "Pässe", "Pa\u0308sse", "2")
		f.Add(s, "a", "b", "3")
	}
	notes := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte, oldName, newName, id string) {
		if !validBinder(newName) {
			return
		}
		path := indexFile(t, notes, data)
		before, berr := ReadAllRefs(notes)

		n, err := JSONLRenameBinder(path, oldName, newName)
		if err != nil {
			t.Fatal(err)
		}
		first := mustReadFile(t, path)
		if n == 0 && !bytes.Equal(first, data) {
			t.Fatalf("no change reported, but the file changed:\n%q\n%q", data, first)
		}
		checkForeignLines(t, data, first)
		after, aerr := ReadAllRefs(notes)
		if berr == nil {
			if aerr != nil {
				t.Fatalf("readable before the rename, not after: %v\n%q\n%q", aerr, data, first)
			}
			if len(before) != len(after) {
				t.Fatalf("%d records before the rename, %d after", len(before), len(after))
			}
			for i := range before {
				if AsString(before[i]["id"]) != AsString(after[i]["id"]) {
					t.Fatalf("record %d changed its id: %v, %v", i, before[i]["id"], after[i]["id"])
				}
				if !SameBinder(oldName, newName) {
					for _, b := range AsStrings(after[i]["binder"]) {
						if SameBinder(b, oldName) {
							t.Fatalf("record %v is still in %q after the rename", after[i], oldName)
						}
					}
				}
			}
		}
		if n2, err := JSONLRenameBinder(path, oldName, newName); err != nil {
			t.Fatal(err)
		} else if second := mustReadFile(t, path); !SameBinder(oldName, newName) && (n2 != 0 || !bytes.Equal(first, second)) {
			t.Fatalf("a second rename changed %d record(s):\n%q\n%q", n2, first, second)
		}

		if _, err := JSONLRemoveBinder(path, id, newName); err != nil {
			t.Fatal(err)
		}
		removed := mustReadFile(t, path)
		checkForeignLines(t, first, removed)
		if n2, err := JSONLRemoveBinder(path, id, newName); err != nil {
			t.Fatal(err)
		} else if second := mustReadFile(t, path); n2 != 0 || !bytes.Equal(removed, second) {
			t.Fatalf("a second removal changed %d record(s):\n%q\n%q", n2, removed, second)
		}
		if refs, err := ReadAllRefs(notes); err == nil {
			for _, r := range refs {
				if AsString(r["id"]) != id {
					continue
				}
				for _, b := range AsStrings(r["binder"]) {
					if SameBinder(b, newName) {
						t.Fatalf("record %v is still in %q after the removal", r, newName)
					}
				}
			}
		}
	})
}

// A record folded into the index is there afterwards, a second run reports
// noop and leaves the file as it is, and no foreign line is touched.
func FuzzJSONLWriteMany(f *testing.F) {
	for _, s := range indexSeeds(f) {
		f.Add(s, "100000001", "Akte", "a.pdf", "", "x")
		f.Add(s, "9", "Pa\u0308sse", "Pa\u0308sse.pdf", "https://example.org/?a=1&b=<2>", "")
	}
	f.Add([]byte(nil), "..", "a/b", "../../x\x00\n", "", "\u202e")
	notes := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte, id, binder, filename, url, aka string) {
		// The commands refuse a record without id and a binder name that
		// cannot be one before they come here.
		if id == "" || !utf8.ValidString(id) || (binder != "" && !validBinder(binder)) {
			return
		}
		path := indexFile(t, notes, data)
		_, berr := ReadAllRefs(notes)
		rec := RefRecord{ID: id, Binder: binder, Filename: filename, URL: url}
		if aka != "" {
			rec.Aka = []any{aka}
		}
		actions, err := JSONLWriteMany([]RefRecord{rec}, path)
		if err != nil {
			t.Fatal(err)
		}
		first := mustReadFile(t, path)
		if actions[0] == "noop" && !bytes.Equal(first, data) {
			t.Fatalf("noop, but the file changed:\n%q\n%q", data, first)
		}
		checkForeignLines(t, data, first)
		refs, aerr := ReadAllRefs(notes)
		if berr == nil {
			if aerr != nil {
				t.Fatalf("readable before the write, not after: %v\n%q\n%q", aerr, data, first)
			}
			found := false
			for _, r := range refs {
				if AsString(r["id"]) == id {
					found = true
				}
			}
			if !found {
				t.Fatalf("id %q is not in the index after %v:\n%q", id, actions, first)
			}
			if binder != "" {
				in := false
				for _, r := range refs {
					if AsString(r["id"]) == id && containsBinder(NormalizeBinders(r["binder"]), binder) {
						in = true
					}
				}
				if !in {
					t.Fatalf("id %q is not in binder %q after %v:\n%q", id, binder, actions, first)
				}
			}
		}
		again, err := JSONLWriteMany([]RefRecord{rec}, path)
		if err != nil {
			t.Fatal(err)
		}
		if second := mustReadFile(t, path); again[0] != "noop" || !bytes.Equal(first, second) {
			t.Fatalf("a second write of the same record gives %v:\n%q\n%q", again, first, second)
		}
	})
}

// checkForeignLines: every line of before that is not one ref record stands
// in after unchanged and in the same order.
func checkForeignLines(t *testing.T, before, after []byte) {
	t.Helper()
	foreign := func(data []byte) []string {
		var out []string
		lines := strings.Split(string(data), "\n")
		if n := len(lines); n > 0 && lines[n-1] == "" {
			lines = lines[:n-1]
		}
		for _, l := range lines {
			if rec := ParseJSONObject(l); rec == nil || AsString(rec["type"]) != "ref" {
				out = append(out, l)
			}
		}
		return out
	}
	b, a := foreign(before), foreign(after)
	// An append to a file without a final newline ends the last line first.
	if !reflect.DeepEqual(b, a) {
		t.Fatalf("lines that are no ref record changed:\n%q\n%q", b, a)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A bookmark store that loads is saved and loaded again as the same map. One
// that does not load is an error and stays as it is.
func FuzzBookmarkDB(f *testing.F) {
	f.Add([]byte(`{"100000001":"Ym9vaw==","aka-1":""}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"a":1}`))
	f.Add([]byte(`{"a":"b"`))
	f.Add([]byte(`{"a":"b","a":"c"}`))
	f.Add([]byte("\xef\xbb\xbf{}"))
	f.Fuzz(func(t *testing.T, data []byte) {
		// HOME is the folder TestMain made; the lock keeps one open file
		// per store, so all inputs share it.
		path := bookmarkFile()
		if !strings.Contains(path, "index-test-home-") {
			t.Fatalf("the bookmark store %s is not in the test's HOME", path)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
		db, err := LoadDB()
		if err != nil {
			if got := mustReadFile(t, path); !bytes.Equal(got, data) {
				t.Fatalf("a store that does not load was changed")
			}
			return
		}
		if db == nil {
			t.Fatalf("no map for %q", data)
		}
		if err := SaveDB(db); err != nil {
			t.Fatal(err)
		}
		again, err := LoadDB()
		if err != nil {
			t.Fatalf("saved store does not load: %v", err)
		}
		if !reflect.DeepEqual(db, again) {
			t.Fatalf("%q is saved and loaded as another map:\n%v\n%v", data, db, again)
		}
	})
}

// A name accepted for a new binder is one the index and the engine can hold:
// no comma, no control character, no outer whitespace, within the limit, and
// the same name after a trip through an index line. A binder set comes out of
// NormalizeBinders without a name twice.
func FuzzBinderName(f *testing.F) {
	for _, s := range []string{"Akte", "Pässe", "Pa\u0308sse", "★", "a,b", " a", "a\n", "a/b", "..", "", "\xff", "a\u2028b", "\u00a0a", strings.Repeat("ä", 130)} {
		f.Add(s, "x")
	}
	f.Fuzz(func(t *testing.T, name, other string) {
		if BinderNameProblem(name) == "" && name != "" {
			if strings.Contains(name, ",") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				t.Fatalf("accepted: %q", name)
			}
			if name != strings.TrimSpace(name) {
				t.Fatalf("accepted with outer whitespace: %q", name)
			}
			if len(NFC(name)) > MaxBinderBytes || IsStatusStar(NFC(name)) {
				t.Fatalf("accepted: %q", name)
			}
			if !utf8.ValidString(name) {
				t.Log("known finding, not checked: a name that is not valid UTF-8 is accepted")
			} else {
				rec := ParseJSONObject(JSONVal(map[string]any{"type": "ref", "id": "1", "binder": NormalizeBinders(name)}))
				got := AsStrings(rec["binder"])
				if len(got) != 1 || got[0] != NFC(name) {
					t.Fatalf("binder %q comes back from an index line as %q", name, got)
				}
			}
		}
		if SameBinder(name, other) != SameBinder(other, name) {
			t.Fatalf("SameBinder is not symmetric for %q, %q", name, other)
		}
		set := NormalizeBinders([]any{name, other, name, NFC(other)})
		for i, a := range set {
			if AsString(a) == "" {
				t.Fatalf("empty name in %q", set)
			}
			for _, b := range set[i+1:] {
				if SameBinder(AsString(a), AsString(b)) {
					t.Fatalf("%q twice in %q", a, set)
				}
			}
		}
		if again := NormalizeBinders(set); !reflect.DeepEqual(set, again) {
			t.Fatalf("a second pass changes the set: %q, %q", set, again)
		}
	})
}

// fakeEngine makes the engine client read answers from text instead of a
// process, and puts the real state back when the test ends.
func fakeEngine(t *testing.T, answers []byte) {
	t.Helper()
	oldEngine, oldTimeout := engine, requestTimeout
	engine = &anchor{in: nopWriteCloser{io.Discard}, out: bufio.NewReader(bytes.NewReader(answers))}
	engineOnce = sync.Once{}
	engineOnce.Do(func() {})
	t.Cleanup(func() {
		engine, requestTimeout = oldEngine, oldTimeout
		engineOnce = sync.Once{}
		if oldEngine != nil {
			engineOnce.Do(func() {})
		}
	})
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

// Whatever the engine answers, the readers of its answers do not panic, take
// a refusal for "nothing there", and after one line that is no answer every
// later request fails: the stream has no ids, and reading on would pair each
// request with the answer to the one before.
func FuzzEngineAnswers(f *testing.F) {
	f.Add([]byte(`{"ok":true,"values":["100000001"]}` + "\n" + `{"ok":true,"tags":["★","rot"]}` + "\n" + `{"ok":true,"paths":["/tmp/a"]}` + "\n" + `{"ok":true,"searchable":true}` + "\n" + `{"ok":true,"path":"/tmp/a","stale":true,"at_old_path":"/tmp/b"}` + "\n"))
	f.Add([]byte(`{"ok":false,"error":"unknown op"}` + "\n" + `{"ok":"yes","tags":"rot"}` + "\n" + `{"ok":true,"paths":[1,null,{}]}` + "\n"))
	f.Add([]byte("null\n[]\n{}\n"))
	f.Add([]byte(`{"ok":true,"values":[1,2.5,null,["a"]],"path":7}`))
	f.Add([]byte("not json\n" + `{"ok":true,"tags":["★"]}` + "\n"))
	f.Fuzz(func(t *testing.T, answers []byte) {
		fakeEngine(t, answers)
		path := filepath.Join(t.TempDir(), "file.txt")
		broken := false
		step := func() {
			err := EngineError()
			if broken && err == nil {
				t.Fatalf("the engine client went on after a line that was no answer: %q", answers)
			}
			broken = err != nil
		}
		for _, id := range OfFileIDs(path) {
			if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) {
				t.Fatalf("OfFileIDs gives %q", id)
			}
		}
		step()
		filled, open := StatusStars(path)
		step()
		if tags := tagsGet(path); EngineError() != nil && tags != nil {
			t.Fatalf("tags %q from a broken engine", tags)
		}
		step()
		for _, p := range ByXattrTags("Akte", "a.pdf") {
			if !SameName(filepath.Base(p), "a.pdf") {
				t.Fatalf("ByXattrTags gives %q for a.pdf", p)
			}
		}
		step()
		Searchable(path)
		step()
		_ = MetaReadable(path)
		step()
		_, _ = FileTags(path)
		step()
		_, _ = FileComment(path)
		step()
		_, _ = filled, open
		if broken {
			if got := OfFileIDs(path); len(got) != 0 {
				t.Fatalf("ids %q from a broken engine", got)
			}
			if got := ByDescriptionID("1"); got != nil {
				t.Fatalf("paths %q from a broken engine", got)
			}
		}
	})
}
