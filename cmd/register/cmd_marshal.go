package main

// cmd_marshal — pack a binder into a portable tar.gz container.
//
// Container layout:
//   <name>/
//     manifest.jsonl   a {"type":"head",…} line (system, bases), the index
//                      records, one {"type":"note",…} line per packed note
//     files/           the target files
//     notes/           the associated Markdown annotation notes
//
// Each record with a file says where the file was (base and path, see
// transfer.go), its size and sha256, its free Finder tags and comment; file
// and markdown are paths relative to <name>/. The archive carries no xattrs —
// unmarshal rebuilds metadata from the manifest, keeping the format OS-neutral.
// origin, the path relative to collections/, is written as well, for a
// register before format 2, which reads only that; unmarshal reads base and
// path when they are there.
//
// Note on manifest key order: the manifest preserves the record's input
// key order; this Go port emits map order. The manifest is machine-read by
// unmarshal (order-insensitive), so this is a deliberate, harmless deviation.

import (
	"github.com/rhsev/fileregister/v2/internal/index"

	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	unorm "golang.org/x/text/unicode/norm"
)

// marshalSanitize makes a filesystem-safe container/file base name — the same
// mapping the annotation-note names use, so a binder's artifacts share one slug.
func marshalSanitize(name string) string {
	return sanitizeBinderName(name)
}

// marshalDirName is the container's folder and default file name for binder.
// A binder named ".." (or ".") would make the staging folder the temp dir's
// parent and the container "...tar.gz"; such names become "binder".
func marshalDirName(binder string) string {
	name := marshalSanitize(binder)
	if name == "" || name == "." || name == ".." {
		return "binder"
	}
	return name
}

// marshalNameKey folds a name for uniqueness decisions: staging dirs, albums
// and unpacked containers must stay collision-free on case- and
// normalization-insensitive filesystems too, so uniqueness is decided on the
// least discriminating form regardless of where the container was built.
func marshalNameKey(s string) string {
	return strings.ToLower(unorm.NFC.String(s))
}

// marshalUniqueName returns a name not already in taken and claims it,
// appending -1, -2, … before the extension. taken holds marshalNameKey forms.
func marshalUniqueName(base string, taken map[string]bool) string {
	if k := marshalNameKey(base); !taken[k] {
		taken[k] = true
		return base
	}
	ext := filepath.Ext(base)
	stem := base[:len(base)-len(ext)]
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s-%d%s", stem, i, ext)
		if k := marshalNameKey(cand); !taken[k] {
			taken[k] = true
			return cand
		}
	}
}

func cmdMarshal(args []string) int {
	binder := ""
	out := ""
	allNotes := false
	withFinder := true
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--binder" && i+1 < len(args):
			i++
			binder = args[i]
		case strings.HasPrefix(a, "--binder="):
			binder = strings.TrimPrefix(a, "--binder=")
		case a == "--out" && i+1 < len(args):
			i++
			out = args[i]
		case strings.HasPrefix(a, "--out="):
			out = strings.TrimPrefix(a, "--out=")
		case a == "--all-notes":
			allNotes = true
		case a == "--no-finder":
			withFinder = false
		case a == "-h" || a == "--help":
			fmt.Println("Usage: register marshal --binder <name> [--out <file>.tar.gz] [--all-notes] [--no-finder]")
			return 0
		case a == "-v" || a == "--version":
			fmt.Println("register marshal " + registerVersion)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				return unknownOption("marshal", a)
			}
		}
	}

	if binder == "" {
		binder = os.Getenv("REGISTER_BINDER")
	}
	if binder == "" {
		fmt.Fprintln(os.Stderr, "Error: --binder is required (or set REGISTER_BINDER env var)")
		fmt.Fprintln(os.Stderr, "Usage: register marshal --binder <name> [--out <file>.tar.gz]")
		return 1
	}

	notesDir, err := notesDir()
	if err != nil {
		return 1
	}

	if out == "" {
		out = marshalDirName(binder) + ".tar.gz"
	}
	if abs, aerr := filepath.Abs(out); aerr == nil {
		out = abs
	}
	if !strings.HasSuffix(out, ".tar.gz") && !strings.HasSuffix(out, ".tgz") {
		fmt.Fprintln(os.Stderr, "Error: --out must end in .tar.gz (or .tgz)")
		return 1
	}

	fmt.Fprintf(os.Stderr, "Collecting records for binder '%s'…\n", binder)

	all, err := index.ReadAllRefs(notesDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		return 1
	}
	var records []map[string]any
	for _, r := range all {
		for _, b := range index.AsStrings(r["binder"]) {
			if index.SameBinder(b, binder) {
				records = append(records, r)
				break
			}
		}
	}
	if len(records) == 0 {
		fmt.Fprintf(os.Stderr, "No records for binder '%s'. Nothing to marshal.\n", binder)
		return 0
	}

	// Resolve every record's bookmark (URL records carry no path and are handled
	// without a file payload below).
	resolutions, rerr := resolveRecords(records)
	resolved := map[string]string{}
	for id, r := range resolutions {
		resolved[id] = r.Path
	}
	if rerr != nil {
		fmt.Fprintf(os.Stderr, "Error: fileanchor batch resolve failed: %v — container would be incomplete\n", rerr)
		return 1
	}

	// Annotation notes carrying this binder's ids, grouped by note file.
	idsSet := map[string]bool{}
	for _, r := range records {
		idsSet[index.AsString(r["id"])] = true
	}
	notesForIDs := map[string][]map[string]any{}
	annos, aerr := readAnnotations(notesDir)
	if aerr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v — container would be incomplete\n", aerr)
		return 1
	}
	for _, r := range annos {
		if idsSet[index.AsString(r["id"])] {
			nf := index.AsString(r["_note_file"])
			notesForIDs[nf] = append(notesForIDs[nf], r)
		}
	}

	// jsonl_root: paths are recorded relative to the index/jsonl directory.
	collections := filepath.Join(notesDir, "collections")
	rootDir := notesDir
	if st, serr := os.Stat(collections); serr == nil && st.IsDir() {
		rootDir = collections
	}
	jsonlRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		jsonlRoot = rootDir
	}

	missing := 0
	urls := 0
	var skippedNotes []string

	tmp, err := os.MkdirTemp("", "fileregister-marshal")
	if err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	root := filepath.Join(tmp, marshalDirName(binder))
	filesDir := filepath.Join(root, "files")
	notesOut := filepath.Join(root, "notes")
	if err := os.MkdirAll(filesDir, 0755); err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		return 1
	}
	if err := os.MkdirAll(notesOut, 0755); err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		return 1
	}

	classifier := newBaseClassifier(notesDir)

	// notePack: note path → {file, origin}. Binder notes (origin inside
	// collections/) always travel; scattered notes (origin escaping via ..) only
	// with --all-notes.
	type packEntry struct{ file, origin, path string }
	notePack := map[string]packEntry{}
	notesTaken := map[string]bool{}
	var noteKeys []string
	for k := range notesForIDs {
		noteKeys = append(noteKeys, k)
	}
	sort.Strings(noteKeys)
	for _, note := range noteKeys {
		if _, serr := os.Stat(note); serr != nil {
			continue
		}
		realNote, rerr := filepath.EvalSymlinks(note)
		if rerr != nil {
			realNote = note
		}
		origin, oerr := filepath.Rel(jsonlRoot, realNote)
		if oerr != nil {
			origin = realNote
		}
		if strings.HasPrefix(origin, "..") && !allNotes {
			skippedNotes = append(skippedNotes, origin)
			continue
		}
		name := marshalUniqueName(filepath.Base(note), notesTaken)
		if err := copyFile(note, filepath.Join(notesOut, name)); err != nil {
			fmt.Fprintln(os.Stderr, "register:", err)
			return 1
		}
		_, notePath := classifier.classify(realNote)
		notePack[note] = packEntry{file: "notes/" + name, origin: origin, path: notePath}
	}

	// Preferred annotation note per id — binder notes win over scattered ones.
	mdForID := map[string]string{}
	packedNotes := make([]string, 0, len(notePack))
	for note := range notePack {
		packedNotes = append(packedNotes, note)
	}
	sort.Slice(packedNotes, func(i, j int) bool {
		pi, pj := notePack[packedNotes[i]], notePack[packedNotes[j]]
		si, sj := scatteredRank(pi.origin), scatteredRank(pj.origin)
		if si != sj {
			return si < sj
		}
		return pi.origin < pj.origin
	})
	for _, note := range packedNotes {
		for _, r := range notesForIDs[note] {
			id := index.AsString(r["id"])
			if _, ok := mdForID[id]; !ok {
				mdForID[id] = notePack[note].file
			}
		}
	}

	fileRel := map[string]string{}
	facts := map[string]map[string]any{}
	filesTaken := map[string]bool{}
	var manifest []map[string]any

	for _, rec := range records {
		id := index.AsString(rec["id"])
		src := resolved[id]

		if index.URLRef(rec) {
			urls++ // pure data — no file payload to stage
		} else if _, done := fileRel[id]; !done {
			f := map[string]any{}
			if st, serr := os.Stat(src); src != "" && serr == nil && !st.Mode().IsRegular() {
				// A folder or package (.graffle, .rtfd) has no single content
				// to pack. The record goes along without it, and the rest of
				// the binder is packed.
				missing++
				if base, rel := classifier.classify(src); base != "" {
					f["base"], f["path"] = base, rel
				}
				fmt.Fprintf(os.Stderr, "  Warning: %s is a folder or package — record marshaled without its file\n", filepath.Base(src))
			} else if src != "" && index.FileExists(src) {
				name := marshalUniqueName(filepath.Base(src), filesTaken)
				size, sum, cerr := copyFileHashed(src, filepath.Join(filesDir, name))
				if cerr != nil {
					fmt.Fprintln(os.Stderr, "register:", cerr)
					return 1
				}
				fileRel[id] = "files/" + name
				f["base"], f["path"] = classifier.classify(src)
				f["origin"] = collectionsRel(jsonlRoot, src)
				f["size"], f["sha256"] = size, sum
				if withFinder {
					addFinderFields(f, rec, src)
				}
			} else {
				missing++
				if base, rel := classifier.classify(resolutions[id].LastPath); base != "" {
					f["base"], f["path"] = base, rel
				}
				fmt.Fprintf(os.Stderr, "  Warning: file for id %s not found — record marshaled without its file\n", id)
			}
			facts[id] = f
		}

		entry := map[string]any{}
		for k, v := range rec {
			if !strings.HasPrefix(k, "_") { // drop injected provenance
				entry[k] = v
			}
		}
		for k, v := range facts[id] {
			entry[k] = v
		}
		entry["file"] = nilIfEmpty(fileRel[id])
		entry["markdown"] = nilIfEmpty(mdForID[id])
		manifest = append(manifest, entry)
	}

	// One note line per packed annotation note.
	for _, note := range noteKeys {
		if pack, ok := notePack[note]; ok {
			manifest = append(manifest, map[string]any{
				"type": "note", "file": pack.file, "base": baseNotes, "path": pack.path,
				"origin": pack.origin,
			})
		}
	}
	notesPacked := len(notePack)

	head := map[string]any{"type": "head", "format": 2, "register": registerVersion,
		"system": runtime.GOOS, "bases": classifier.roots, "finder": withFinder}
	manifest = append([]map[string]any{head}, manifest...)

	// Checked writes: a short write here (ENOSPC while staging) would tar a
	// silently truncated manifest that imports as a subset on the other side.
	mf, err := os.Create(filepath.Join(root, "manifest.jsonl"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "register:", err)
		return 1
	}
	for _, e := range manifest {
		if _, werr := fmt.Fprintln(mf, index.JSONVal(e)); werr != nil {
			_ = mf.Close() // the write error above is the one reported
			fmt.Fprintf(os.Stderr, "Error: writing manifest failed: %v\n", werr)
			return 1
		}
	}
	if cerr := mf.Close(); cerr != nil {
		fmt.Fprintf(os.Stderr, "Error: writing manifest failed: %v\n", cerr)
		return 1
	}

	// As in snapshot: a container already at out stays until the new one is
	// complete, and a failed tar leaves no half-written file in its place.
	partial := out + ".partial"
	_ = os.Remove(partial) // what an earlier run left, if anything
	if err := tarCreate(partial, tmp, filepath.Base(root)); err != nil {
		_ = os.Remove(partial)
		fmt.Fprintf(os.Stderr, "Error: tar failed to create %s\n", out)
		return 1
	}
	if err := os.Rename(partial, out); err != nil {
		_ = os.Remove(partial)
		fmt.Fprintf(os.Stderr, "Error: writing %s failed: %v\n", out, err)
		return 1
	}

	fmt.Printf("Marshaled '%s' → %s\n", binder, out)
	fmt.Printf("  records      : %d\n", len(records))
	fmt.Printf("  files packed : %d\n", len(records)-missing-urls)
	if urls > 0 {
		fmt.Printf("  url records  : %d\n", urls)
	}
	if notesPacked > 0 {
		fmt.Printf("  notes packed : %d\n", notesPacked)
	}
	if missing > 0 {
		fmt.Printf("  missing files: %d\n", missing)
	}
	if len(skippedNotes) > 0 {
		fmt.Printf("  notes not packed (outside collections/, use --all-notes): %d\n", len(skippedNotes))
		for _, n := range skippedNotes {
			fmt.Printf("    - %s\n", n)
		}
	}
	// As in snapshot: the container is written, and the exit code says that
	// a file is not in it.
	if missing > 0 {
		return 1
	}
	return 0
}

// collectionsRel is src relative to the index folder, the origin a register
// before format 2 places a file by.
func collectionsRel(jsonlRoot, src string) string {
	real, err := filepath.EvalSymlinks(src)
	if err != nil {
		real = src
	}
	if rel, err := filepath.Rel(jsonlRoot, real); err == nil {
		return rel
	}
	return real
}

// scatteredRank is 1 for a scattered note (origin escaping via ..), else 0.
func scatteredRank(origin string) int {
	if strings.HasPrefix(origin, "..") {
		return 1
	}
	return 0
}

// nilIfEmpty returns nil for "" so the manifest emits JSON null (rather than
// nil), or the string otherwise.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// copyFile copies file contents from src to dst.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }() // opened for reading only
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// tarCreate packs dir/name into the gzipped tar out. Plain tar, so the
// container unpacks on any system; tarCreateArgs keeps macOS's own metadata
// out, and GNU tar on Linux stores none unless asked.
func tarCreate(out, dir, name string) error {
	args := append(append([]string{}, tarCreateArgs...), "-czf", out, "-C", dir, name)
	cmd := exec.Command("tar", args...)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
