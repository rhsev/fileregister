package index

import (
	"os"
	"testing"
)

// TestMain points HOME at a throwaway directory for the whole package run —
// bookmarkFile() reads HOME on every call, and a test reaching SaveDB would
// otherwise rewrite the developer's own bookmark store. See the note in
// cmd/register/main_test.go.
func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "index-test-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", tmp); err != nil {
		panic(err) // the tests must not run against the real HOME
	}
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}
