package index

import (
	"strings"
	"testing"
)

func TestBinderNameProblem(t *testing.T) {
	cases := map[string]string{
		"Steuer 2024":                  "",
		"2024:berlin":                  "",
		"Übersicht":                    "",
		"★":                            "is the status mark ★",
		"☆":                            "is the status mark ☆",
		"★ Favoriten":                  "",
		"☆ Ablage":                     "",
		strings.Repeat("b", 245):       "",
		"Müller, Hans":                 "contains a comma",
		"a\nb":                         "contains a control character",
		" Steuer":                      "has leading or trailing whitespace",
		"Steuer ":                      "has leading or trailing whitespace",
		strings.Repeat("b", 246):       "is longer than 245 bytes",
		strings.Repeat("ü", 122) + "x": "",
		strings.Repeat("ü", 123):       "is longer than 245 bytes",
	}
	for name, want := range cases {
		if got := BinderNameProblem(name); got != want {
			t.Errorf("BinderNameProblem(%.20q) = %q, want %q", name, got, want)
		}
	}
}
