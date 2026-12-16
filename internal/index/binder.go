package index

// binder — what a binder name may be. A binder ends up on files as a Finder
// tag or a kMDItemProjects entry, so it follows fileanchor's label rule
// (fileanchor PLATFORMS.md), the same on every OS: Linux keeps tags as a
// comma-separated list, and a newline ends a Finder tag name.

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxBinderBytes is how long a new binder name may be, measured NFC as it is
// stored. fileanchor's label limit is 255 bytes. The binder's note,
// collections/binder_<name>.md, has ten bytes more than the name, and a file
// name holds 255 bytes on Linux (on APFS 255 characters), so the name stops
// ten bytes earlier: a binder that could be tagged but whose note could not
// be created failed at promote, album and order.
const MaxBinderBytes = 255 - len("binder_") - len(".md")

// SameBinder reports whether two binder names name the same binder: equal
// once both are NFC, case kept. A name typed by hand or pasted from the Finder
// can stand in a note decomposed (NFD); it looks the same and is the same
// binder, and grubber's filters already find it so. Every comparison of a
// binder name goes through here — the Markdown layer's and the index layer's
// alike, readers' and writers' — or one of them finds a binder the other
// misses, and the same binder shows up twice in `register list`.
//
// SameLabel (normalize.go) is the same rule; this name stays because the
// binder is what the callers talk about.
func SameBinder(a, b string) bool { return SameLabel(a, b) }

// BinderNameProblem says why name cannot be a new binder, or "" if it can.
// Only names being introduced are checked (add, rename's new name, write,
// unmarshal); existing binders stay usable, so one with a comma can still be
// renamed away.
func BinderNameProblem(name string) string {
	// The tags backend writes a binder as a Finder tag, and ★ and ☆ are the
	// tags fileregister owns as its status marks: removing such a binder would
	// strip the mark from files still in the register.
	if n := norm.NFC.String(name); IsStatusStar(n) {
		return "is the status mark " + n
	}
	// An index line is JSON and a note is YAML, and neither holds a byte
	// that is not UTF-8: the name would come back with U+FFFD in its place,
	// as another binder.
	if !utf8.ValidString(name) {
		return "is not valid UTF-8"
	}
	if strings.Contains(name, ",") {
		return "contains a comma"
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "contains a control character"
	}
	first, _ := utf8.DecodeRuneInString(name)
	last, _ := utf8.DecodeLastRuneInString(name)
	if unicode.IsSpace(first) || unicode.IsSpace(last) {
		return "has leading or trailing whitespace"
	}
	if len(norm.NFC.String(name)) > MaxBinderBytes {
		return "is longer than " + strconv.Itoa(MaxBinderBytes) + " bytes"
	}
	return ""
}
