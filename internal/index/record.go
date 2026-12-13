package index

// record — the index ref-record layer: reading the index and resolving a key.
//
// Unlike listAll's reader (which drops binderless records — bookmarks with no
// binder to list), this keeps every `type:"ref"` record, because key resolution
// matches by id/aka across the whole index including binderless bookmarks.
//
// Records are kept as untyped maps so tolerant field access (id may be a
// number or string, binder/aka a scalar or an array) ports faithfully.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Record is the slim per-membership view used by the pure-register list:
// type/id/binder only, decoded tolerantly (id may be a number, binder a legacy
// scalar) stays possible.
type Record struct {
	Type    string
	ID      string   // decoded manually with UseNumber
	Binders []string // binder is a set (array)
}

var errNotARecord = errors.New("not one JSON record")

// ReadIndex returns the active memberships from collections/*.jsonl — every
// type:ref record with a non-empty binder set (bookmarks are skipped).
func ReadIndex(notesDir string) ([]Record, error) {
	dir := filepath.Join(notesDir, "collections")
	entries, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Strings(entries)

	var recs []Record
	for _, f := range entries {
		// As in ReadAllRefs: a file or line that cannot be read is an error
		// naming the place. Skipped, its memberships would be missing from
		// the list without a word.
		fh, err := os.Open(f)
		if err != nil {
			return nil, fmt.Errorf("cannot read index file %s: %w", f, err)
		}
		scanner := bufio.NewScanner(fh)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // same limit as ReadAllRefs
		n := 0
		for scanner.Scan() {
			n++
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			dec := json.NewDecoder(strings.NewReader(line))
			dec.UseNumber()
			var raw map[string]json.RawMessage
			// As ParseJSONObject: null is no record, and nothing may follow
			// the object. Two records glued onto one line were read as the
			// first here, while every other reader stopped at the line.
			err := dec.Decode(&raw)
			if err == nil && raw == nil {
				err = errNotARecord
			}
			if err == nil {
				if _, terr := dec.Token(); terr != io.EOF {
					err = errNotARecord
				}
			}
			if err != nil {
				_ = fh.Close()
				return nil, fmt.Errorf("%s:%d is not one JSON record — fix or remove that line", f, n)
			}
			// type must be "ref"
			var typ string
			if err := json.Unmarshal(raw["type"], &typ); err != nil || typ != "ref" {
				continue
			}
			// binder is a set (array) — schema 3. A legacy scalar string is
			// still read, but loudly: the write path never emits it, so any
			// occurrence is a straggler to fix by hand (NOTES-schema.md).
			// Records with an empty set are skipped — bookmarks have no
			// binder to list.
			var binders []string
			if b, ok := raw["binder"]; ok {
				if json.Unmarshal(b, &binders) != nil {
					var single string
					if json.Unmarshal(b, &single) == nil && single != "" {
						binders = []string{single}
						fmt.Fprintf(os.Stderr, "Warning: %s: legacy scalar binder %q (schema 3 expects an array) — fix the line by hand\n", filepath.Base(f), single)
					}
				}
			}
			clean := binders[:0]
			for _, b := range binders {
				if strings.TrimSpace(b) != "" {
					clean = append(clean, b)
				}
			}
			binders = clean
			if len(binders) == 0 {
				continue
			}
			// id: stringify (numbers → decimal string, strings → unchanged)
			var id string
			if rawID, ok := raw["id"]; ok {
				// try as json.Number first
				var num json.Number
				if err := json.Unmarshal(rawID, &num); err == nil {
					id = num.String()
				} else {
					_ = json.Unmarshal(rawID, &id) // an id that is neither number nor string stays empty
				}
			}
			recs = append(recs, Record{Type: typ, ID: id, Binders: binders})
		}
		err = scanner.Err()
		_ = fh.Close()
		if err != nil {
			return nil, fmt.Errorf("reading %s stopped after line %d: %w", f, n, err)
		}
	}
	return recs, nil
}

// ReadAllRefs returns every ref record from collections/*.jsonl, sorted by file
// then line — the Go equivalent of read_index(notes_dir) with no binder filter.
// An index file that cannot be read, or a line that is not one JSON object, is
// an error naming the place: skipping it would hide its records, and add or
// reindex would then mint duplicates of them.
func ReadAllRefs(notesDir string) ([]map[string]any, error) {
	dir := filepath.Join(notesDir, "collections")
	entries, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sort.Strings(entries)

	var recs []map[string]any
	for _, f := range entries {
		fh, err := os.Open(f)
		if err != nil {
			return nil, fmt.Errorf("cannot read index file %s: %w", f, err)
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // records can carry long fields
		n := 0
		for sc.Scan() {
			n++
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			rec := ParseJSONObject(line)
			if rec == nil {
				_ = fh.Close()
				return nil, fmt.Errorf("%s:%d is not one JSON record — fix or remove that line", f, n)
			}
			if t, _ := rec["type"].(string); t != "ref" {
				continue
			}
			rec["_note_file"] = f // provenance; dropped on any re-serialize
			recs = append(recs, rec)
		}
		err = sc.Err()
		_ = fh.Close()
		if err != nil {
			return nil, fmt.Errorf("reading %s stopped after line %d: %w", f, n, err)
		}
	}
	return recs, nil
}

// ParseJSONObject decodes one JSON object line into a map, numbers preserved as
// json.Number (so id 100000002 stringifies exactly, not as 1.0000e8). Returns nil
// on any error or a non-object.
// Anything after the object makes the line unparseable: two records glued onto
// one line (cat of a file without a final newline) would otherwise read as
// the first, and a rewrite would drop the second.
func ParseJSONObject(line string) map[string]any {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var m map[string]any
	if dec.Decode(&m) != nil {
		return nil
	}
	// Nothing may follow the object: More() is false before a stray closing
	// bracket, so the next token is asked for.
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return m
}

// AsString renders a decoded JSON value as its display string: nil→"", numbers
// to their decimal literal, arrays to a bracketed, quoted list (["a", "b"]).
// This form is part of the on-screen and golden-file contract.
func AsString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = inspectElem(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return fmt.Sprintf("%v", x)
	}
}

// inspectElem renders one array element: strings get
// double-quoted, nil is "nil", everything else uses to_s.
func inspectElem(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case nil:
		return "nil"
	default:
		return AsString(v)
	}
}

// Truthy reports presence: only nil and false are falsey (an empty string
// is Truthy — so `puts "…" if rec["filename"]` prints even for "").
func Truthy(v any) bool {
	return v != nil && v != false
}

// AsStrings coerces a field to a string slice: nil→[], an array→each element,
// any other scalar→a one-element slice.
func AsStrings(v any) []string {
	if v == nil {
		return nil
	}
	if arr, ok := v.([]any); ok {
		out := make([]string, 0, len(arr))
		for _, e := range arr {
			out = append(out, AsString(e))
		}
		return out
	}
	return []string{AsString(v)}
}

// AkaList returns a record's aka handles, mirroring Array(rec["aka"]).
func AkaList(rec map[string]any) []string {
	return AsStrings(rec["aka"])
}

// ResolveKey finds the index record whose id or one of whose aka handles is
// key (aka are unique across the index). Returns nil if none.
//
// An aka matches through SameLabel, not ==: a handle with a diacritic is typed
// on the keyboard (NFC) in one place and pasted out of a file name (NFD) in
// another, and a composable `open "$(register resolve …)"` that fails on the
// form is a dead end with nothing to see.
func ResolveKey(recs []map[string]any, key string) map[string]any {
	for _, r := range recs {
		if AsString(r["id"]) == key {
			return r
		}
		for _, a := range AkaList(r) {
			if SameLabel(a, key) {
				return r
			}
		}
	}
	return nil
}

// URLRef reports whether a record's locator is a URL instead of a bookmark.
func URLRef(rec map[string]any) bool {
	return AsString(rec["url"]) != ""
}

// RefURL returns the record's URL locator, or "" for a file (bookmark) ref.
func RefURL(rec map[string]any) string {
	if URLRef(rec) {
		return AsString(rec["url"])
	}
	return ""
}
