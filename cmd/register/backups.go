package main

// backups — the user's own list of places that hold old versions or copies.

import (
	"github.com/rhsev/fileregister/v2/internal/index"

	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// backupEntry is one line of the list: a folder, or a folder name that
// counts wherever it occurs in a path.
type backupEntry struct {
	line     string   // as written, for messages
	prefixes []string // a folder: its path as written and with symlinks resolved, each ending in "/"
	segment  string   // a folder name: "/name/"
}

// backupsFile is the list's place: ~/.config/fileregister/backups. It is kept
// on each machine by hand, like fileanchor's roots, and names places the
// built-in rules do not know: a backupdir set in a sync profile, a clone, a
// sync tool's versions folder.
func backupsFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "fileregister", "backups")
}

var backupsCache struct {
	sync.Mutex
	file    string
	mtime   time.Time
	size    int64
	entries []backupEntry
}

// backupEntries reads the list, once per state of the file: audit asks for
// every record.
func backupEntries() []backupEntry {
	file := backupsFile()
	st, err := os.Stat(file)
	if file == "" || err != nil {
		return nil
	}
	c := &backupsCache
	c.Lock()
	defer c.Unlock()
	if c.file == file && c.mtime.Equal(st.ModTime()) && c.size == st.Size() {
		return c.entries
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	c.file, c.mtime, c.size = file, st.ModTime(), st.Size()
	c.entries = parseBackups(string(data))
	return c.entries
}

// parseBackups reads one entry per line. A line that starts with / or ~ is a
// folder, and every file below it lies in a backup. Any other line is a folder
// name that marks a backup wherever it occurs. Empty lines and lines that
// start with # are skipped. Nothing is a pattern: a list that decides where an
// original never lies takes each place as it is written.
func parseBackups(text string) []backupEntry {
	var out []backupEntry
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		e := backupEntry{line: line}
		if strings.HasPrefix(line, "/") || strings.HasPrefix(line, "~") {
			dir := filepath.Clean(index.ExpandPath(line))
			if dir == "/" {
				continue // the whole disk is not a backup
			}
			e.prefixes = []string{index.NFC(dir) + "/"}
			if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
				e.prefixes = append(e.prefixes, index.NFC(real)+"/")
			}
		} else {
			e.segment = "/" + index.NFC(strings.Trim(line, "/")) + "/"
		}
		out = append(out, e)
	}
	return out
}

// listedBackup says in which listed place path lies, or "".
func listedBackup(path string) string {
	entries := backupEntries()
	if len(entries) == 0 {
		return ""
	}
	p := index.NFC(path)
	for _, e := range entries {
		if e.segment != "" && strings.Contains(p, e.segment) {
			return "in the backup '" + e.line + "'"
		}
		for _, prefix := range e.prefixes {
			if strings.HasPrefix(p, prefix) {
				return "in the backup '" + e.line + "'"
			}
		}
	}
	return ""
}
