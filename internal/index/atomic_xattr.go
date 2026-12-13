//go:build darwin || linux

package index

import (
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// copyXattrs copies every extended attribute of src onto dst. A rewrite
// replaces the file, and the user's Finder tags, comment and color live in
// xattrs on it: without the copy, rewriting a note dropped them.
//
// An attribute of the user's that cannot be copied is an error, so that the
// caller leaves the old file, which has it, in place. The system's own
// attributes are copied as far as the system lets a program set them
// (usersXattr).
func copyXattrs(src, dst string) error {
	size, err := unix.Listxattr(src, nil)
	if err != nil || size <= 0 {
		return nil // nothing to keep, or a file system without attributes
	}
	names := make([]byte, size)
	if size, err = unix.Listxattr(src, names); err != nil {
		return nil
	}
	start := 0
	for i := 0; i < size; i++ {
		if names[i] != 0 {
			continue
		}
		name := string(names[start:i])
		start = i + 1
		if name == "" {
			continue
		}
		n, err := unix.Getxattr(src, name, nil)
		var value []byte
		if err == nil {
			value = make([]byte, n)
			n, err = unix.Getxattr(src, name, value)
		}
		if err == nil {
			err = unix.Setxattr(dst, name, value[:n], 0)
		}
		if err != nil && usersXattr(runtime.GOOS, name) {
			return fmt.Errorf("its attribute %s could not be kept: %w", name, err)
		}
	}
	return nil
}

// usersXattr reports whether an attribute holds something the user put on the
// file. On Linux that is the user. namespace: security., system. and trusted.
// belong to the kernel and its policy, which sets them on a new file itself
// and refuses a program that tries. On macOS it is everything but Apple's own
// bookkeeping (com.apple.provenance, com.apple.macl and the like, which a
// program may not set), and of Apple's names the ones that carry Finder tags,
// comment, color and the resource fork.
func usersXattr(goos, name string) bool {
	if goos == "linux" {
		return strings.HasPrefix(name, "user.")
	}
	if !strings.HasPrefix(name, "com.apple.") {
		return true
	}
	return strings.HasPrefix(name, "com.apple.metadata:") ||
		name == "com.apple.FinderInfo" || name == "com.apple.ResourceFork"
}
