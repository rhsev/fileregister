package main

// cmd_audit — read-only consistency report (index ↔ files ↔ xattr).

import (
	"github.com/rhsev/fileregister/v2/internal/index"

	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// auditRecordIndex is what the index says of the files it knows: one key per
// file and name it stands under, a binder or a kept tag. Keyed by the
// canonical name, as ghostReport looks it up: a binder typed composed and
// stored decomposed (or the reverse) is one binder, and its members are no
// ghosts.
func auditRecordIndex(records []map[string]any, resolved map[string]string) map[string]bool {
	recordIndex := map[string]bool{}
	for _, rec := range records {
		rp := resolved[index.AsString(rec["id"])]
		if rp == "" {
			continue
		}
		for _, b := range index.AsStrings(rec["binder"]) {
			recordIndex[index.PathKey(rp)+"|"+index.CanonLabel(b)] = true
		}
		// A kept tag is the user's own, not a leftover of a membership.
		for _, t := range index.KeptTags(rec) {
			recordIndex[index.PathKey(rp)+"|"+index.CanonLabel(t)] = true
		}
	}
	return recordIndex
}

// ghostReport prints a ghost entry (a file tagged with a binder that the index
// doesn't record) and returns "ghost", or "" if it's a known record. A copy of a
// registered file (cp, Finder's Duplicate, a copied folder) carries the
// original's metadata; adding it would only register a duplicate, so it is
// named as a copy instead, and "copy" returned. A file in the Trash or a
// backup is an old version that kept its metadata: nothing is printed for it,
// and "parked" returned, so the caller can count it.
func ghostReport(fpath, binderName, layer string, recordIndex map[string]bool, db map[string]string) string {
	fpath = strings.TrimSpace(fpath)
	if fpath == "" {
		return ""
	}
	key := index.PathKey(fpath) + "|" + index.CanonLabel(binderName)
	if recordIndex[key] {
		return ""
	}
	if trashOrBackup(fpath) != "" {
		return "parked"
	}
	if id, orig := index.CopiedFrom(db, fpath); id != "" {
		fmt.Printf("  COPY (%s) [%s] %s\n", layer, binderName, filepath.Base(fpath))
		fmt.Printf("    path: %s\n", fpath)
		fmt.Printf("    copy of record %s: %s\n", id, orig)
		fmt.Println("    → nothing to do; it carries the original's metadata. Add it only if it is meant to be a file of its own.")
		return "copy"
	}
	fmt.Printf("  GHOST (%s) [%s] %s\n", layer, binderName, filepath.Base(fpath))
	fmt.Printf("    path: %s\n", fpath)
	fmt.Printf("    → run: register add %s --binder %s\n", shellQuote(fpath), shellQuote(binderName))
	return "ghost"
}

// shellQuote quotes s for a command line the user may paste into a shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// binderTag renders a record's binder list for a report line; a binderless
// record shows as "no binder".
func binderTag(binders []string) string {
	if len(binders) == 0 {
		return "no binder"
	}
	return strings.Join(binders, ", ")
}

func cmdAudit(args []string) int {
	binderFilter := ""
	hasBinderFilter := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--binder" && i+1 < len(args):
			i++
			binderFilter = args[i]
			hasBinderFilter = true
		case strings.HasPrefix(a, "--binder="):
			binderFilter = strings.TrimPrefix(a, "--binder=")
			hasBinderFilter = true
		case a == "-h" || a == "--help":
			fmt.Println("Usage: register audit [options]")
			return 0
		case a == "-v" || a == "--version":
			fmt.Println("register audit " + registerVersion)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				return unknownOption("audit", a)
			}
		}
	}

	nd, err := notesDir()
	if err != nil {
		return 1
	}

	fmt.Fprintln(os.Stderr, "Collecting type:ref records…")
	all, refsOK := loadRefs(nd)
	if !refsOK {
		return 1
	}
	db, err := index.LoadDB()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	var active, bookmarks []map[string]any
	for _, r := range all {
		binders := nonEmptyBinders(r)
		if hasBinderFilter {
			match := false
			for _, b := range binders {
				if index.SameBinder(b, binderFilter) {
					match = true
					break
				}
			}
			if !match {
				continue
			}
		}
		if len(binders) > 0 {
			active = append(active, r)
		} else {
			// A record in no binder still needs a bookmark that resolves and
			// its id on the file and ☆; it carries no binder xattr.
			bookmarks = append(bookmarks, r)
		}
	}
	checked := append(append([]map[string]any{}, active...), bookmarks...)
	if len(checked) == 0 {
		fmt.Println("No active ref records found.")
		return 0
	}

	res, rerr := resolveRecords(checked)
	resolved := make(map[string]string, len(res))
	for id, r := range res {
		resolved[id] = r.Path
	}
	if rerr != nil {
		// With the engine failing, every record would report as broken.
		fmt.Fprintf(os.Stderr, "Error: fileanchor batch resolve failed: %v — cannot audit\n", rerr)
		return 1
	}

	type brokenT struct {
		binders         []string
		noteFile, label string
	}
	type missingFileT struct {
		binders                  []string
		noteFile, refPath, label string
	}
	type missingXattrT struct {
		binder, noteFile, refPath, label, backend, layer string
	}
	type missingIdentityT struct {
		binders        []string
		refPath, label string
		missing        []string
	}
	var missingIdentity []missingIdentityT
	var brokenBookmark, unbound []brokenT
	var missingFile []missingFileT
	var inTrash []missingFileT
	shared := sharedPaths(checked, resolved)
	var missingXattr []missingXattrT
	// Binders the index holds decomposed (normalize.go). Harmless to read —
	// every comparison folds — but a decomposed binder is the form `register
	// list` prints and the Finder Quick Action then offers back, so it keeps
	// seeding new decomposed records and note file names, and `rename` clears
	// it. A decomposed `filename` is left out on purpose: it is only a label,
	// no command rewrites it on request, and a finding nobody can clear would
	// fail every audit for good.
	type notCanonicalT struct {
		binder, label, noteFile string
	}
	var notCanonical []notCanonicalT
	// A file renamed since it was added: the bookmark follows it, the index
	// still holds the old name. Reported, but no reason to exit 1; refresh
	// writes the new name.
	type renamedT struct {
		label, now, path string
	}
	var renamed []renamedT
	// A record whose file lies on a volume that is not mounted. Not judged,
	// like the unreachable entries of direction 3, and no reason to exit 1:
	// repair would skip it too.
	type absentT struct {
		binders           []string
		label, vol, where string
	}
	var absent []absentT
	// The file was found elsewhere and another file lies where it was
	// bookmarked. Which of the two the record means is repair's question.
	var displaced []displacedEntry
	okCount := 0

	fmt.Printf("=== Direction 1: Record → File (%d record(s)) ===\n", len(checked))
	fmt.Println("")

	for _, rec := range checked {
		id := index.AsString(rec["id"])
		binders := nonEmptyBinders(rec)
		noteFile := index.AsString(rec["_note_file"])
		backend := index.XattrBackend(rec)
		label := refLabel(rec)

		for _, b := range binders {
			if b != index.NFC(b) {
				notCanonical = append(notCanonical, notCanonicalT{b, label, noteFile})
			}
		}

		if index.URLRef(rec) {
			okCount++
			continue
		}

		refPath := resolved[id]
		if refPath == "" {
			// No bookmark on this system: another machine bound the file, or
			// it was never placed here. Listed, not judged.
			if res[id].Unbound {
				unbound = append(unbound, brokenT{binders, noteFile, label})
				continue
			}
			if vol := unmountedVolume(res[id].LastPath); vol != "" {
				absent = append(absent, absentT{binders, label, vol, res[id].LastPath})
				continue
			}
			brokenBookmark = append(brokenBookmark, brokenT{binders, noteFile, label})
			continue
		}
		if !index.FileExists(refPath) {
			missingFile = append(missingFile, missingFileT{binders, noteFile, refPath, label})
			continue
		}
		if old := res[id].AtOldPath; old != "" {
			displaced = append(displaced, displacedEntry{binders, label, refPath, old})
			continue
		}
		if trashOrBackup(refPath) != "" {
			inTrash = append(inTrash, missingFileT{binders, noteFile, refPath, label})
			continue
		}
		if now := renamedTo(rec, refPath); now != "" {
			renamed = append(renamed, renamedT{label, now, refPath})
		}
		// The identity layer refresh writes: the id where Spotlight searches it
		// (repair's first lookup), the copy that travels, and the star for its state.
		var lacks []string
		if !index.HasDescriptionID(refPath, id) {
			lacks = append(lacks, idLayerName)
		}
		if index.SyncID(refPath) != id {
			lacks = append(lacks, syncLayerName)
		}
		member := len(binders) > 0
		if filled, open := index.StatusStars(refPath); member && (!filled || open) || !member && (!open || filled) {
			lacks = append(lacks, index.StatusStar(member))
		}
		if len(lacks) > 0 {
			missingIdentity = append(missingIdentity, missingIdentityT{binders, refPath, label, lacks})
		}
		if len(binders) == 0 || backend == "none" {
			if len(lacks) == 0 {
				okCount++
			}
			continue
		}
		// A record counts once, and only when every membership is on the file:
		// the summary speaks of records, not of memberships.
		allPresent := len(lacks) == 0
		for _, binder := range binders {
			if !index.XattrBackendIncludes(refPath, binder, backend) {
				allPresent = false
				layer := layerName(backend)
				missingXattr = append(missingXattr, missingXattrT{binder, noteFile, refPath, label, backend, layer})
			}
		}
		if allPresent {
			okCount++
		}
	}

	needsYou := len(brokenBookmark)+len(missingFile)+len(missingXattr)+len(missingIdentity)+len(inTrash)+len(shared)+len(notCanonical)+len(displaced) > 0
	if !needsYou && len(absent) == 0 && len(unbound) == 0 {
		fmt.Printf("All %d record(s) are consistent.\n", okCount)
	} else {
		if okCount > 0 {
			fmt.Printf("OK: %d record(s)\n", okCount)
		}
		if len(brokenBookmark) > 0 {
			fmt.Println("")
			fmt.Printf("BROKEN BOOKMARK (%d) — bookmark does not resolve:\n", len(brokenBookmark))
			for _, b := range brokenBookmark {
				fmt.Printf("  [%s] %s\n", binderTag(b.binders), b.label)
				fmt.Printf("    in: %s\n", b.noteFile)
				fmt.Println("    → run: register repair")
			}
		}
		if len(missingFile) > 0 {
			fmt.Println("")
			fmt.Printf("MISSING FILE (%d) — bookmark resolves but file not found:\n", len(missingFile))
			for _, m := range missingFile {
				fmt.Printf("  [%s] %s\n", binderTag(m.binders), m.label)
				fmt.Printf("    expected: %s\n", m.refPath)
			}
		}
		if len(inTrash) > 0 {
			fmt.Println("")
			fmt.Printf("IN TRASH OR BACKUP (%d) — the bookmark followed the file there:\n", len(inTrash))
			for _, m := range inTrash {
				fmt.Printf("  [%s] %s\n", binderTag(m.binders), m.label)
				fmt.Printf("    file: %s\n", m.refPath)
				fmt.Println("    → put it back, or remove the record; 'register repair' binds another file that carries the id")
			}
		}
		if len(displaced) > 0 {
			fmt.Println("")
			fmt.Printf("DISPLACED (%d) — the file is elsewhere, and another file has its old place:\n", len(displaced))
			for _, d := range displaced {
				printDisplaced(d)
				fmt.Println("    → run: register repair")
			}
		}
		if len(shared) > 0 {
			fmt.Println("")
			fmt.Printf("SHARED FILE (%d) — several records resolve to one file:\n", len(shared))
			paths := make([]string, 0, len(shared))
			for p := range shared {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			for _, p := range paths {
				ids := shared[p]
				fmt.Printf("  %s\n", p)
				fmt.Printf("    records: %s\n", strings.Join(ids, ", "))
				fmt.Println("    → keep one: the others belong to files that are gone or were copies")
			}
		}
		if len(missingXattr) > 0 {
			fmt.Println("")
			fmt.Printf("MISSING XATTR (%d) — file lacks expected metadata:\n", len(missingXattr))
			for _, mx := range missingXattr {
				fmt.Printf("  [%s] %s (%s)\n", mx.binder, mx.label, mx.backend)
				fmt.Printf("    file: %s\n", mx.refPath)
				fmt.Printf("    expected in: %s\n", mx.layer)
				fmt.Println("    → run: register refresh")
			}
		}
		if len(notCanonical) > 0 {
			fmt.Println("")
			fmt.Printf("NOT CANONICAL (%d) — binder stored decomposed, not NFC\n", len(notCanonical))
			fmt.Println("  (both spellings read alike on screen; they differ in bytes)")
			for _, nc := range notCanonical {
				fmt.Printf("  binder: %s (%s)\n", nc.binder, nc.label)
				fmt.Printf("    in: %s\n", nc.noteFile)
				fmt.Printf("    → run: register rename '%s' '%s'\n", nc.binder, index.NFC(nc.binder))
				fmt.Println("      (the second name is the precomposed one, which is what gets stored)")
			}
		}
		if len(missingIdentity) > 0 {
			fmt.Println("")
			fmt.Printf("MISSING ID (%d) — the file lacks what refresh writes:\n", len(missingIdentity))
			for _, mi := range missingIdentity {
				fmt.Printf("  [%s] %s\n", binderTag(mi.binders), mi.label)
				fmt.Printf("    file: %s\n", mi.refPath)
				fmt.Printf("    missing: %s\n", strings.Join(mi.missing, ", "))
				fmt.Println("    → run: register refresh")
			}
		}
	}

	if len(absent) > 0 {
		fmt.Println("")
		fmt.Printf("ON AN ABSENT VOLUME (%d) — not mounted, so not judged:\n", len(absent))
		for _, a := range absent {
			fmt.Printf("  [%s] %s\n", binderTag(a.binders), a.label)
			fmt.Printf("    last seen: %s\n", a.where)
		}
		fmt.Println("  → mount the volume and run again")
	}

	if len(unbound) > 0 {
		fmt.Println("")
		fmt.Printf("NOT BOUND ON THIS SYSTEM (%d) — no bookmark here, so not judged:\n", len(unbound))
		for _, b := range unbound {
			fmt.Printf("  [%s] %s\n", binderTag(b.binders), b.label)
			fmt.Printf("    in: %s\n", b.noteFile)
		}
		fmt.Println("  → restore from a snapshot binds a file once it is here")
	}

	if len(renamed) > 0 {
		fmt.Println("")
		fmt.Printf("RENAMED (%d) — the file has another name than the index holds:\n", len(renamed))
		for _, r := range renamed {
			fmt.Printf("  %s → %s\n", r.label, r.now)
			fmt.Printf("    file: %s\n", r.path)
		}
		fmt.Println("  → run: register refresh (updates the names in the index)")
	}

	// Direction 2: File → Record (ghost xattr scan via mdfind).
	var binderNames []string
	if hasBinderFilter {
		binderNames = []string{binderFilter}
	} else {
		bseen := map[string]bool{}
		for _, r := range active {
			for _, b := range nonEmptyBinders(r) {
				if !bseen[b] {
					bseen[b] = true
					binderNames = append(binderNames, b)
				}
			}
		}
	}
	if len(binderNames) == 0 {
		if !hasBinderFilter && auditBookmarkDirection(db, checked) {
			needsYou = true
		}
		return auditExit(needsYou)
	}

	fmt.Println("")
	fmt.Printf("=== Direction 2: File → Record (%d binder(s) via %s) ===\n", len(binderNames), direction2Source)
	fmt.Println("")

	recordIndex := auditRecordIndex(active, resolved)

	found := map[string]int{}
	// Files in the Trash or a backup, by place. A file counts once, however
	// many binders it carries.
	parked := map[string]map[string]bool{}
	report := func(f, binderName, layer string) {
		kind := ghostReport(f, binderName, layer, recordIndex, db)
		if kind != "parked" {
			found[kind]++
			return
		}
		f = strings.TrimSpace(f)
		where := trashOrBackup(f)
		if parked[where] == nil {
			parked[where] = map[string]bool{}
		}
		parked[where][index.PathKey(f)] = true
	}
	for _, binderName := range binderNames {
		for _, f := range index.ByXattrItemProjects(binderName, "") {
			report(f, binderName, "itemprojects")
		}
		for _, f := range index.ByXattrTags(binderName, "") {
			report(f, binderName, "tags")
		}
	}

	if found["ghost"]+found["copy"] == 0 {
		fmt.Println("No ghost xattr entries found.")
	} else {
		fmt.Println("")
		fmt.Printf("%d ghost entry(ies), %d copy(ies) of registered files found.\n", found["ghost"], found["copy"])
	}
	places := make([]string, 0, len(parked))
	for where := range parked {
		places = append(places, where)
	}
	sort.Strings(places)
	for _, where := range places {
		fmt.Printf("%d file(s) %s carry a binder's metadata; old versions or copies, nothing to do.\n", len(parked[where]), where)
	}

	if found["ghost"] > 0 {
		needsYou = true
	}
	if !hasBinderFilter && auditBookmarkDirection(db, checked) {
		needsYou = true
	}
	return auditExit(needsYou)
}

// auditExit is 1 while something needs the user, so a monitor can tell, as with
// refresh and repair. Copies and entries on an absent volume are reported but
// do not count: there is nothing to fix, or not yet.
func auditExit(needsYou bool) int {
	if needsYou {
		return 1
	}
	return 0
}

// auditBookmarkDirection prints Direction 3: the bookmark store against the
// index, and reports whether an entry needs the user (orphan, broken, dead or
// malformed). The judging lives in bookmark_health.go, shared with cleanup.
func auditBookmarkDirection(db map[string]string, records []map[string]any) bool {
	if len(db) == 0 {
		return false
	}
	rep, err := classifyBookmarks(db, records)
	findings, ids := rep.findings, rep.ids
	fmt.Println("")
	if err != nil {
		fmt.Println("=== Direction 3: Bookmark → Record ===")
		fmt.Println("")
		fmt.Printf("  Engine error: %v — the bookmark store was not checked\n", err)
		return true
	}
	fmt.Printf("=== Direction 3: Bookmark → Record (%d entry(ies)) ===\n", len(ids))
	fmt.Println("")
	if len(findings) == 0 {
		fmt.Printf("All %d bookmark(s) are claimed by a record and resolve.\n", len(ids))
		return false
	}
	tally := map[string]int{}
	for _, f := range findings {
		tally[f.kind]++
		bookmarkFindingLine(f)
	}
	fmt.Println("")
	fmt.Printf("%d of %d bookmark(s) need attention: %d orphan, %d broken, %d dead, %d malformed, %d unreachable.\n",
		len(findings), len(ids), tally[bmOrphan], tally[bmBroken], tally[bmDead], tally[bmMalformed], tally[bmUnreachable])
	if tally[bmBroken] > 0 {
		fmt.Println("Broken ones are repairable: register repair")
	}
	if tally[bmUnreachable] > 0 {
		if rep.blind {
			fmt.Println("Unreachable ones were not judged: this fileanchor does not report a failed resolve's")
			fmt.Println("recorded path, so a gone file cannot be told from an absent volume. Update to 1.2.0.")
		} else if rep.noCoverage {
			fmt.Println("Unreachable ones were not judged: this fileanchor cannot say whether its search covers")
			fmt.Println("a place, so a gone file cannot be told from one nobody searched for. Update fileanchor.")
		} else {
			fmt.Println(auditUnjudged)
		}
	}
	return tally[bmOrphan]+tally[bmBroken]+tally[bmDead]+tally[bmMalformed] > 0
}
