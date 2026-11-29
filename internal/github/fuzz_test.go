package github

import (
	"strings"
	"testing"
)

// FuzzParsePRRef checks that ParsePRRef never panics and that anything it
// accepts is a usable reference that round-trips through String.
func FuzzParsePRRef(f *testing.F) {
	for _, s := range []string{
		"acme/payments#482",
		"a.b/c-d#1",
		"akshaysangma/lgtme#12",
		"  acme/web#7  ",
		"https://github.com/acme/web/pull/7",
		"https://github.com/acme/web/pull/7/files",
		"https://github.com/acme/web/pull/7#discussion_r123",
		"https://github.com/acme/web.git/pull/0010",
		"http://github.com/acme/web/pull/7",
		"https://github.com/acme/web/issues/7",
		"../etc#1", "acme/..#1", "./x#1", "...#1", "acme/payments#0",
		"acme/payments#-1", "acme/payments", "acme/payments#99999999999999999999",
		"acme/pay ments#1", "ácme/payments#1", "acme/payments#１", "",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ref, err := ParsePRRef(s)
		if err != nil {
			if ref != (PRRef{}) {
				t.Fatalf("ParsePRRef(%q) returned %+v with error %v", s, ref, err)
			}
			return
		}
		for name, part := range map[string]string{"owner": ref.Owner, "repo": ref.Repo} {
			if part == "" {
				t.Fatalf("ParsePRRef(%q): empty %s", s, name)
			}
			if strings.Trim(part, ".") == "" {
				t.Fatalf("ParsePRRef(%q): %s %q is only dots", s, name, part)
			}
			if strings.ContainsAny(part, "/#\\ \t\r\n") {
				t.Fatalf("ParsePRRef(%q): %s %q has a separator or space", s, name, part)
			}
		}
		if ref.Number <= 0 {
			t.Fatalf("ParsePRRef(%q): number %d", s, ref.Number)
		}
		again, err := ParsePRRef(ref.String())
		if err != nil || again != ref {
			t.Fatalf("ParsePRRef(%q) = %+v, but re-parsing %q gives %+v, %v", s, ref, ref.String(), again, err)
		}
	})
}
