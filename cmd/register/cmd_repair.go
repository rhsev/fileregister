package main

// cmd_repair — restore broken bookmarks via Spotlight (register repair).

import (
	"github.com/rhsev/fileregister/v2/internal/index"

	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// repairLabel is the best human label for a record: filename, then title, then id.
func repairLabel(rec map[string]any) string {
	if fn := index.AsString(rec["filename"]); fn != "" {
		return fn
	}
	if title := index.AsString(rec["title"]); title != "" {
		return title
	}
	return index.AsString(rec["id"])
}

// locateCandidates finds candidate paths for a relocated file, by reliability:
// id xattr → filename → xattr-backend + basename. Each stage runs only while
// nothing has been found. Returns unique candidates and whether they came
// from the id stage — the only one that identifies the file, not just a file
// with the same name.
func locateCandidates(id, binder, filename, backend string) ([]string, bool) {
	if c := index.ByDescriptionID(id); len(c) > 0 {
		return uniqStrings(c, false), true
	}
	var candidates []string
	if filename != "" {
		candidates = index.ByFilename(filename)
	}
	if len(candidates) == 0 && filename != "" {
		if backend == "tags" {
			candidates = index.ByXattrTags(binder, filename)
		} else {
			candidates = index.ByXattrItemProjects(binder, filename)
		}
	}
	return uniqStrings(candidates, false), false
}

// confirmReason says why repair asks before it binds candidates: they were
// found by name, several files carry the id, or the one file with the id lies
// on another volume than before. A copy on another volume, a clone for
// instance, carries the same id as the file that went missing.
func confirmReason(byID bool, candidates []string, lastPath string) string {
	switch {
	case !byID:
		return fmt.Sprintf("%d file(s) with the same name, none with the id", len(candidates))
	case len(candidates) > 1:
		return fmt.Sprintf("%d files carry the id", len(candidates))
	default:
		return fmt.Sprintf("Found by id on %s, but the file was on %s",
			volumeLabel(volumeOf(candidates[0])), volumeLabel(volumeOf(lastPath)))
	}
}

// volumeLabel names a mount for a message; "/" is the startup volume.
func volumeLabel(mount string) string {
	if mount == "/" {
		return "the startup volume"
	}
	return mount
}

// sharedPaths maps each resolved path that more than one record resolves to
// onto those ids — two identities on one file, the trace a bad re-bind leaves.
func sharedPaths(records []map[string]any, resolved map[string]string) map[string][]string {
	byKey := map[string][]string{}
	seen := map[string]bool{}
	for _, r := range records {
		id := index.AsString(r["id"])
		if seen[id] || resolved[id] == "" {
			continue
		}
		seen[id] = true
		k := index.PathKey(resolved[id])
		byKey[k] = append(byKey[k], id)
	}
	out := map[string][]string{}
	for _, r := range records {
		id := index.AsString(r["id"])
		if p := resolved[id]; p != "" {
			if ids := byKey[index.PathKey(p)]; len(ids) > 1 {
				out[p] = ids
			}
		}
	}
	return out
}

// candidateProblem says why a found file must not be re-bound under id, or "".
// A copy in the Trash or a backup, and a file that is another record's, carry
// the same name — or even the same id — as the file that went missing.
func candidateProblem(path, id string, db map[string]string, indexIDs map[string]bool) string {
	if where := trashOrBackup(path); where != "" {
		return where
	}
	for _, own := range index.OwnIDs(db, path) {
		if own == id {
			continue
		}
		if _, ok := db[own]; ok || indexIDs[own] {
			return "it is record " + own
		}
	}
	return ""
}

// repairRecord re-binds the relocated file under its EXISTING id, refreshing the
// binder xattr + its star. Returns the (unchanged) id, or "" on failure.
// The second result lists what could not be written on the file; the bookmark
// is renewed either way, and refresh can fill in the rest later.
func repairRecord(rec map[string]any, newPath string) (string, []string) {
	id := index.AsString(rec["id"])
	binders := nonEmptyBinders(rec)
	backend := index.XattrBackend(rec)

	newID, err := index.Rebind(id, newPath)
	if err != nil || newID == "" {
		return "", nil
	}
	var failed []string
	for _, b := range binders {
		if index.XattrBackendAdd(newPath, b, backend) == "failed" {
			failed = append(failed, "binder '"+b+"'")
		}
	}
	if index.StatusMark(newPath, len(binders) > 0) == "failed" {
		failed = append(failed, "the "+index.StatusStar(len(binders) > 0)+" mark")
	}
	return id, failed
}

// setIndexFilename records a repaired file's current name on its index line.
// filename is the display label list and album show; the id stays the identity,
// and note headings are left as they are.
func setIndexFilename(jsonlPath, id, name string) error {
	_, err := setIndexFilenames(jsonlPath, map[string]string{id: name})
	return err
}

// setIndexFilenames records several files' current names (id → name) in one
// rewrite of the index file, and returns how many lines changed.
func setIndexFilenames(jsonlPath string, names map[string]string) (int, error) {
	if !strings.HasSuffix(strings.ToLower(jsonlPath), ".jsonl") {
		return 0, nil
	}
	return index.JSONLRewrite(jsonlPath, func(rec map[string]any) (map[string]any, bool) {
		name, ok := names[index.AsString(rec["id"])]
		if !ok || index.SameName(index.AsString(rec["filename"]), name) {
			return rec, false
		}
		rec["filename"] = index.CanonLabel(name)
		return rec, true
	})
}

// renamedTo returns the name the record's file now has when the index still
// holds another one, or "". The two Unicode forms of a name count as one: a
// file the Finder created carries its name decomposed, the index precomposed.
func renamedTo(rec map[string]any, path string) string {
	old := index.AsString(rec["filename"])
	if index.URLRef(rec) || old == "" || path == "" {
		return ""
	}
	if now := filepath.Base(path); !index.SameName(old, now) {
		return now
	}
	return ""
}

var digitsRe = regexp.MustCompile(`^\d+$`)

func cmdRepair(args []string) int {
	interactive := false
	for _, a := range args {
		switch a {
		case "--interactive":
			interactive = true
		case "-h", "--help":
			fmt.Println("Usage: register repair [options]")
			return 0
		case "-v", "--version":
			fmt.Println("register repair " + registerVersion)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				return unknownOption("repair", a)
			}
		}
	}

	nd, err := notesDir()
	if err != nil {
		return 1
	}

	fmt.Fprintln(os.Stderr, "Collecting type:ref records…")
	active, refsOK := loadRefs(nd) // repair the bookmark blob for every record, bookmarks included
	if !refsOK {
		return 1
	}
	if len(active) == 0 {
		fmt.Println("No ref records found.")
		return 0
	}

	db, err := index.LoadDB()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	indexIDs := map[string]bool{}
	for _, r := range active {
		indexIDs[index.AsString(r["id"])] = true
	}

	fmt.Fprintf(os.Stderr, "Resolving bookmarks for %d record(s)…\n", len(active))
	resolved, rerr := resolveRecords(active)
	if rerr != nil {
		// With the engine failing, every record looks broken — repairing now
		// would re-bind healthy bookmarks to whatever Spotlight finds.
		fmt.Fprintf(os.Stderr, "Error: fileanchor batch resolve failed: %v — refusing to repair\n", rerr)
		return 1
	}

	// A record with no bookmark on this system is not broken: another
	// machine bound the file, and restore binds it here. It is named at the
	// end and left alone, as audit and refresh do.
	var broken, unbound []map[string]any
	for _, r := range active {
		res := resolved[index.AsString(r["id"])]
		if index.URLRef(r) || res.Path != "" {
			continue
		}
		if res.Unbound {
			unbound = append(unbound, r)
			continue
		}
		broken = append(broken, r)
	}
	printUnbound := func() {
		if len(unbound) == 0 {
			return
		}
		fmt.Println("")
		fmt.Printf("Not bound on this system (%d) — no bookmark here; restore binds a file once it is here:\n", len(unbound))
		for _, r := range unbound {
			fmt.Printf("  [%s] %s (id: %s)\n", binderTag(nonEmptyBinders(r)), repairLabel(r), index.AsString(r["id"]))
		}
	}
	// A record whose file was found elsewhere while another file lies where it
	// was bookmarked. The bookmark resolves, but refresh will not renew it
	// until it is settled which of the two files the record means.
	var displaced []map[string]any
	for _, r := range active {
		if !index.URLRef(r) && resolved[index.AsString(r["id"])].AtOldPath != "" {
			displaced = append(displaced, r)
		}
	}
	// A record whose bookmark followed its file into the Trash or a backup.
	// A sync that renames a folder leaves this: the old folder is moved to
	// the backup, and the file in the new folder carries the same id.
	var parked []map[string]any
	for _, r := range active {
		res := resolved[index.AsString(r["id"])]
		if !index.URLRef(r) && res.Path != "" && res.AtOldPath == "" && trashOrBackup(res.Path) != "" {
			parked = append(parked, r)
		}
	}
	if len(broken) == 0 && len(displaced) == 0 && len(parked) == 0 {
		fmt.Println("All bookmarks resolve correctly. Nothing to repair.")
		printUnbound()
		return 0
	}

	if len(broken) > 0 {
		fmt.Printf("Found %d broken bookmark(s).\n", len(broken))
	}
	if len(displaced) > 0 {
		fmt.Printf("Found %d displaced file(s).\n", len(displaced))
	}
	if len(parked) > 0 {
		fmt.Printf("Found %d file(s) in the Trash or a backup.\n", len(parked))
	}
	fmt.Println("")

	stdin := bufio.NewReader(os.Stdin)
	repaired := 0
	type unresolvedT struct{ id, binder, title, noteFile string }
	var notFound []unresolvedT
	offline := map[string]int{}
	partial := 0

	// bind re-binds rec to newPath under its unchanged id and reports it.
	bind := func(rec map[string]any, newPath, binderLabel, label string) {
		id := index.AsString(rec["id"])
		if rid, failed := repairRecord(rec, newPath); rid != "" {
			fmt.Printf("  Repaired: re-bound id %s (unchanged)\n", id)
			// SameName, not !=: a file the Finder or Apple Mail created carries
			// its name decomposed, the index holds it precomposed, and a raw
			// comparison calls that a rename. It would rewrite the index to the
			// decomposed form and report two names that read identically.
			if old, nw := index.AsString(rec["filename"]), filepath.Base(newPath); old != "" && !index.SameName(old, nw) {
				if err := setIndexFilename(index.AsString(rec["_note_file"]), id, nw); err != nil {
					fmt.Fprintf(os.Stderr, "  Warning: could not update the file name in the index: %v\n", err)
				} else {
					fmt.Printf("  File name in the index: %s → %s\n", old, nw)
				}
			}
			if len(failed) > 0 {
				fmt.Printf("  But could not write %s on the file — run 'register refresh' once it is writable\n",
					strings.Join(failed, ", "))
				partial++
			}
			repaired++
		} else {
			fmt.Printf("  Failed to create new bookmark for %s\n", newPath)
			notFound = append(notFound, unresolvedT{id, binderLabel, label, index.AsString(rec["_note_file"])})
		}
		fmt.Println("")
	}

	for _, rec := range broken {
		id := index.AsString(rec["id"])
		binders := nonEmptyBinders(rec)
		label := repairLabel(rec)
		binderLabel := strings.Join(binders, ", ")

		fmt.Printf("Repairing: [%s] %s\n", binderLabel, label)

		// A file on a volume that is not mounted is not missing. Searching
		// would find a copy elsewhere and bind the record to it for good.
		lastPath := resolved[id].LastPath
		if vol := unmountedVolume(lastPath); vol != "" {
			fmt.Printf("  On volume '%s', which is not mounted — skipped\n\n", vol)
			offline[vol]++
			continue
		}

		firstBinder := ""
		if len(binders) > 0 {
			firstBinder = binders[0]
		}
		found, byID := locateCandidates(id, firstBinder, index.AsString(rec["filename"]), index.XattrBackend(rec))
		var candidates []string
		for _, c := range found {
			if why := candidateProblem(c, id, db, indexIDs); why != "" {
				fmt.Printf("  Ignored %s: %s\n", c, why)
				continue
			}
			candidates = append(candidates, c)
		}

		// Only a single hit by id is taken without asking, and only on the
		// volume the file was on. A hit by name is some file with that name.
		newPath := ""
		sure := byID && len(candidates) == 1 &&
			(lastPath == "" || volumeOf(lastPath) == volumeOf(candidates[0]))
		if sure {
			newPath = candidates[0]
			fmt.Printf("  Found: %s\n", newPath)
		} else if len(candidates) > 0 {
			why := confirmReason(byID, candidates, lastPath)
			if interactive {
				fmt.Fprintf(os.Stderr, "  %s — please confirm:\n", why)
				for i, c := range candidates {
					fmt.Fprintf(os.Stderr, "    %d. %s\n", i+1, c)
				}
				fmt.Fprintf(os.Stderr, "  Choose [1-%d] or blank to skip: ", len(candidates))
				choice, _ := stdin.ReadString('\n')
				choice = strings.TrimSpace(choice)
				if digitsRe.MatchString(choice) {
					if idx, _ := strconv.Atoi(choice); idx-1 >= 0 && idx-1 < len(candidates) {
						newPath = candidates[idx-1]
					}
				}
			} else {
				fmt.Printf("  %s — rerun with --interactive to confirm:\n", why)
				for _, c := range candidates {
					fmt.Printf("    %s\n", c)
				}
			}
		}

		if newPath == "" && interactive {
			newPath = promptForPath(rec, stdin)
			// A typed path gets the check a found candidate gets: no file
			// in the Trash, none that is another record's.
			if newPath != "" {
				if why := candidateProblem(newPath, id, db, indexIDs); why != "" {
					fmt.Fprintf(os.Stderr, "  Not bound: %s is %s\n", newPath, why)
					newPath = ""
				}
			}
		}

		if newPath == "" {
			notFound = append(notFound, unresolvedT{id, binderLabel, label, index.AsString(rec["_note_file"])})
			if len(candidates) > 0 {
				fmt.Println("  Not bound without confirmation — skipped")
			} else {
				fmt.Println("  Not found — skipped")
			}
			fmt.Println("")
			continue
		}

		bind(rec, newPath, binderLabel, label)
	}

	for _, rec := range displaced {
		id := index.AsString(rec["id"])
		label := repairLabel(rec)
		binderLabel := strings.Join(nonEmptyBinders(rec), ", ")
		now, old := resolved[id].Path, resolved[id].AtOldPath

		fmt.Printf("Settling: [%s] %s\n", binderLabel, label)
		fmt.Printf("  file:      %s\n", now)
		fmt.Printf("  old place: %s\n", old)

		// The file found elsewhere is the one that was bookmarked. It is taken
		// without asking when it alone carries the id as well. A program that
		// saves a new file and keeps the old one under another name leaves
		// the same picture, so every other case is the user's to decide.
		newPath := ""
		why := ""
		switch problem := candidateProblem(now, id, db, indexIDs); {
		case trashOrBackup(now) != "" && carriesID(old, id) && candidateProblem(old, id, db, indexIDs) == "":
			// A sync wrote the new version in place and moved the old one
			// away. The record means the file that is still in its place.
			newPath = old
			fmt.Printf("  The file is %s, the one in its old place carries the id\n", problem)
		case problem != "":
			why = "The file is " + problem
		case !carriesID(now, id):
			why = "The file does not carry the id"
		case carriesID(old, id):
			why = "Both files carry the id"
		default:
			newPath = now
			fmt.Println("  The file carries the id, the one in its old place does not")
		}
		if newPath == "" && interactive {
			fmt.Fprintf(os.Stderr, "  %s — which one is the record's file?\n", why)
			fmt.Fprintf(os.Stderr, "    1. %s\n    2. %s\n", now, old)
			fmt.Fprint(os.Stderr, "  Choose [1-2] or blank to skip: ")
			choice, _ := stdin.ReadString('\n')
			switch strings.TrimSpace(choice) {
			case "1":
				newPath = now
			case "2":
				newPath = old
			}
			if newPath != "" {
				if problem := candidateProblem(newPath, id, db, indexIDs); problem != "" {
					fmt.Fprintf(os.Stderr, "  Not bound: %s is %s\n", newPath, problem)
					newPath = ""
				}
			}
		} else if newPath == "" {
			fmt.Printf("  %s — rerun with --interactive to choose\n", why)
		}
		if newPath == "" {
			notFound = append(notFound, unresolvedT{id, binderLabel, label, index.AsString(rec["_note_file"])})
			fmt.Println("  Not bound without confirmation — skipped")
			fmt.Println("")
			continue
		}
		bind(rec, newPath, binderLabel, label)
	}

	for _, rec := range parked {
		id := index.AsString(rec["id"])
		label := repairLabel(rec)
		binders := nonEmptyBinders(rec)
		binderLabel := strings.Join(binders, ", ")
		now := resolved[id].Path

		fmt.Printf("Settling: [%s] %s\n", binderLabel, label)
		fmt.Printf("  file: %s (%s)\n", now, trashOrBackup(now))

		// Only a file that carries the id can take the record over. A file
		// with the same name is not looked for: the bookmark still resolves,
		// so nothing is missing.
		firstBinder := ""
		if len(binders) > 0 {
			firstBinder = binders[0]
		}
		var candidates []string
		if found, byID := locateCandidates(id, firstBinder, "", index.XattrBackend(rec)); byID {
			for _, c := range found {
				if index.PathKey(c) == index.PathKey(now) {
					continue
				}
				if why := candidateProblem(c, id, db, indexIDs); why != "" {
					fmt.Printf("  Ignored %s: %s\n", c, why)
					continue
				}
				candidates = append(candidates, c)
			}
		}

		newPath := ""
		switch {
		case len(candidates) == 0:
			fmt.Println("  No other file carries the id — put the file back, or remove the record")
		case len(candidates) == 1 && volumeOf(now) == volumeOf(candidates[0]):
			newPath = candidates[0]
			fmt.Printf("  Found: %s\n", newPath)
		case interactive:
			fmt.Fprintf(os.Stderr, "  %s — please confirm:\n", confirmReason(true, candidates, now))
			for i, c := range candidates {
				fmt.Fprintf(os.Stderr, "    %d. %s\n", i+1, c)
			}
			fmt.Fprintf(os.Stderr, "  Choose [1-%d] or blank to skip: ", len(candidates))
			choice, _ := stdin.ReadString('\n')
			choice = strings.TrimSpace(choice)
			if digitsRe.MatchString(choice) {
				if idx, _ := strconv.Atoi(choice); idx-1 >= 0 && idx-1 < len(candidates) {
					newPath = candidates[idx-1]
				}
			}
		default:
			fmt.Printf("  %s — rerun with --interactive to confirm:\n", confirmReason(true, candidates, now))
			for _, c := range candidates {
				fmt.Printf("    %s\n", c)
			}
		}
		if newPath == "" {
			notFound = append(notFound, unresolvedT{id, binderLabel, label, index.AsString(rec["_note_file"])})
			if len(candidates) > 0 {
				fmt.Println("  Not bound without confirmation — skipped")
			}
			fmt.Println("")
			continue
		}
		bind(rec, newPath, binderLabel, label)
	}

	fmt.Printf("Repair complete: %d repaired, %d unresolved.\n", repaired, len(notFound))
	if partial > 0 {
		fmt.Printf("%d of the repaired file(s) are missing metadata — see above.\n", partial)
	}
	for vol, n := range offline {
		fmt.Printf("%d record(s) on volume '%s', which is not mounted — they resolve again once it is connected.\n", n, vol)
	}

	if len(notFound) > 0 {
		fmt.Println("")
		fmt.Printf("Unresolved (%d):\n", len(notFound))
		for _, r := range notFound {
			fmt.Printf("  [%s] %s (id: %s)\n", r.binder, r.title, r.id)
			fmt.Printf("    in: %s\n", r.noteFile)
		}
		fmt.Println("")
		fmt.Println("Hint: run with --interactive to provide paths manually.")
	}
	printUnbound()
	// Non-zero while something needs the user, so a monitor can tell. A file
	// on a volume that is not mounted needs nothing but the volume.
	if len(notFound) > 0 || partial > 0 {
		return 1
	}
	return 0
}

// promptForPath asks the user for a path when a file cannot be located.
func promptForPath(rec map[string]any, stdin *bufio.Reader) string {
	label := index.AsString(rec["title"])
	if label == "" {
		label = index.AsString(rec["id"])
	}
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintf(os.Stderr, "Cannot locate file for: [%s] %s (id: %s)\n", strings.Join(index.AsStrings(rec["binder"]), ", "), label, index.AsString(rec["id"]))
	fmt.Fprint(os.Stderr, "  Enter path (or blank to skip): ")
	path, _ := stdin.ReadString('\n')
	path = expandHome(strings.TrimSpace(path))
	if path == "" {
		return ""
	}
	if !index.FileExists(path) {
		fmt.Fprintf(os.Stderr, "  No file at %s\n", path)
		return ""
	}
	return path
}
