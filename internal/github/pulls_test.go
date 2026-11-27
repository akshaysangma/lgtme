package github

import "testing"

func TestParsePRRef(t *testing.T) {
	ok := map[string]PRRef{
		"acme/payments#482":                        {Owner: "acme", Repo: "payments", Number: 482},
		"https://github.com/acme/web/pull/7/files": {Owner: "acme", Repo: "web", Number: 7},
		"a.b/c-d#1": {Owner: "a.b", Repo: "c-d", Number: 1},
	}
	for in, want := range ok {
		got, err := ParsePRRef(in)
		if err != nil || got != want {
			t.Errorf("ParsePRRef(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"../etc#1", "acme/..#1", "./x#1", "acme/payments#0", "acme/payments", "acme/payments#-1", ""} {
		if _, err := ParsePRRef(in); err == nil {
			t.Errorf("ParsePRRef(%q) succeeded, want error", in)
		}
	}
}
