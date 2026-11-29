package main

import (
	"testing"

	"github.com/akshaysangma/lgtme/internal/github"
)

func TestOpenURL(t *testing.T) {
	if got := openURL(47823, "k1", nil); got != "http://127.0.0.1:47823/#k=k1" {
		t.Errorf("home: %s", got)
	}
	ref := &github.PRRef{Owner: "Acme", Repo: "Web", Number: 7}
	if got := openURL(47823, "k1", ref); got != "http://127.0.0.1:47823/#k=k1&pr=acme/web/7" {
		t.Errorf("PR: %s", got)
	}
}
