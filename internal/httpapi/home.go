package httpapi

import (
	"net/http"

	"github.com/akshaysangma/lgtme/internal/app"
	"github.com/akshaysangma/lgtme/internal/github"
)

// handleHomePRs returns GitHub's lists for the home page (?refresh=1 asks
// GitHub again instead of returning earlier results).
func (s *Server) handleHomePRs(w http.ResponseWriter, r *http.Request) {
	h, err := s.App.Home(r.Context(), r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// handleRecent lists the PRs opened in LGTMe before.
func (s *Server) handleRecent(w http.ResponseWriter, r *http.Request) {
	rs, err := s.App.Recent(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rs)
}

// handleOpen resolves a pasted PR reference or link and loads the PR, so the
// home page can report a typo or a missing PR before leaving the page.
func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input string `json:"input"`
	}
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	ref, err := github.ParsePRInput(req.Input)
	if err != nil {
		writeError(w, &app.Error{Status: http.StatusBadRequest, Code: "bad_pr", Msg: err.Error()})
		return
	}
	o, err := s.App.Open(r.Context(), canonical(ref))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}
