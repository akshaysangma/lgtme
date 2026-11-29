//go:build devserver || e2e

package devserver

import (
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/akshaysangma/lgtme/internal/agent"
)

// AgentModel is a model the fake agent offers.
type AgentModel struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// ModelState mirrors the server's model picker state (internal/app.ModelState).
type ModelState struct {
	Model        string       `json:"model"`
	Source       string       `json:"source"`
	Default      string       `json:"default"`
	Env          string       `json:"env,omitempty"`
	AgentDefault string       `json:"agentDefault,omitempty"`
	Active       string       `json:"active,omitempty"`
	Available    []AgentModel `json:"available"`
	Custom       bool         `json:"custom"`
	Switch       string       `json:"switch,omitempty"`
	ResumeKeeps  bool         `json:"resumeKeepsModel,omitempty"`
	Error        string       `json:"error,omitempty"`
}

// ModelRequest is what the UI sent to PUT …/model (recorded for tests).
type ModelRequest struct {
	Model      *string `json:"model"`
	SetDefault bool    `json:"setDefault"`
}

var claudeModels = []AgentModel{
	{ID: "sonnet", Name: "Sonnet", Description: "The latest Sonnet"},
	{ID: "opus", Name: "Opus", Description: "The latest Opus: slower, for harder questions"},
	{ID: "haiku", Name: "Haiku", Description: "The latest Haiku: fastest"},
}

// opencodeModels is a long list, as OpenCode sends (the menu filters it).
var opencodeModels = func() []AgentModel {
	var out []AgentModel
	for _, m := range []string{"Claude Haiku 4.5", "Claude Opus 4.8", "Claude Opus 5", "Claude Sonnet 4.6", "Claude Sonnet 5", "Claude Sonnet 5.5"} {
		out = append(out, AgentModel{ID: "anthropic/" + strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(m, " ", "-"), ".", "-")), Name: "anthropic/" + m})
	}
	for _, m := range []string{"Big Pickle", "DeepSeek V4.1 Flash Free", "Flint 40B Free", "Nemotron 3.5 Lightning Free", "Seaglass Alpha Free", "Tidepool Alpha Free"} {
		out = append(out, AgentModel{ID: "opencode/" + strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(m, " ", "-"), ".", "-")), Name: "opencode/" + m})
	}
	return out
}()

const opencodeDefault = "opencode/seaglass-alpha-free"

var modelNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]*$`)

// chosenModel resolves a PR's model like the server: the PR's choice, then
// LGTME_AGENT_MODEL, then the saved default.
func (s *Server) chosenModel(pr string) (string, string) {
	switch {
	case s.prModels[pr] != nil:
		return *s.prModels[pr], "pr"
	case s.opt.EnvModel != "":
		return s.opt.EnvModel, "env"
	case s.defModel != "":
		return s.defModel, "default"
	}
	return "", "agent"
}

// reportedModel is the model id the fake agent "reports" for an answer.
func (s *Server) reportedModel(pr string) string {
	m, _ := s.chosenModel(pr)
	if s.opt.Agent == "opencode" {
		if m == "" {
			return opencodeDefault
		}
		return m
	}
	switch m {
	case "", "sonnet":
		return "claude-sonnet-5-5"
	case "opus", "haiku":
		return "claude-" + m + "-5-5"
	}
	return m
}

func (s *Server) modelState(pr string) ModelState {
	m, src := s.chosenModel(pr)
	st := ModelState{Model: m, Source: src, Default: s.defModel, Env: s.opt.EnvModel, Active: s.activeModel, Error: s.modelErr[pr]}
	switch s.opt.Agent {
	case "opencode":
		st.Available, st.AgentDefault, st.Switch = opencodeModels, opencodeDefault, "live"
	default:
		st.Available, st.Custom, st.Switch, st.ResumeKeeps = claudeModels, true, "resume", true
	}
	if s.opt.ModelSwitch != "" {
		st.Switch = s.opt.ModelSwitch
	}
	return st
}

func (s *Server) agentFor(pr string) AgentState {
	a := s.agent
	m := s.modelState(pr)
	a.Model = &m
	if s.hasThreads(pr) {
		a.SessionID = SessionID
		if s.opt.Agent == "opencode" {
			a.SessionID = OpenCodeSessionID
		}
		var h agent.TerminalResumer
		switch s.opt.Agent {
		case "":
			h = &agent.Claude{}
		case "opencode":
			h = &agent.OpenCode{}
		}
		if w := s.workspace; h != nil && w.State == "ready" && w.Home != "" {
			a.ResumeCommand = "cd " + agent.ShellQuote(w.Home) + " && " + h.ResumeCommand(a.SessionID, w.Worktree)
		}
	}
	return a
}

// The fake conversation's ids (Claude Code, OpenCode), once the PR has a
// thread, and the agent's folder (LGTMe's clean folder) until SetHome.
const (
	SessionID         = "5f0c1a2e-7b3d-4e8f-9a6b-1c2d3e4f5a6b"
	OpenCodeSessionID = "ses_dd823523dffeARZG0HfNB538YZ"
	CleanHome         = "/home/dev/.lgtme/home/acme/payments"
)

func (s *Server) hasThreads(pr string) bool {
	for _, t := range s.threads {
		if t.pr == pr {
			return true
		}
	}
	return false
}

// ModelRequests returns what the UI sent to PUT …/model.
func (s *Server) ModelRequests() []ModelRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ModelRequest(nil), s.modelReqs...)
}

func (s *Server) chooseModel(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req ModelRequest
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k, _, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	if req.Model != nil && *req.Model != "" && (len(*req.Model) > 200 || !modelNameRE.MatchString(*req.Model)) {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_model", msg: "\"" + *req.Model + "\" isn't a model name"}
	}
	if req.SetDefault && req.Model == nil {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_model", msg: "Pick a model to use as the default"}
	}
	s.modelReqs = append(s.modelReqs, req)
	model := req.Model
	if req.SetDefault {
		s.defModel = *model
		if s.opt.EnvModel == "" {
			model = nil
		}
	}
	if model == nil {
		delete(s.prModels, k)
	} else {
		v := *model
		s.prModels[k] = &v
	}
	delete(s.modelErr, k)
	a := s.agentFor(k)
	s.emit("agent.state", a)
	return a, nil
}

// AgentOverview mirrors the home page's Agent card (internal/app.AgentOverview).
type AgentOverview struct {
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	Agents         []AgentChoice `json:"agents"`
	Fixed          bool          `json:"fixed,omitempty"`
	Modes          []string      `json:"modes,omitempty"`
	ModeChoice     string        `json:"modeChoice,omitempty"`
	PermissionMode string        `json:"permissionMode,omitempty"`
	Model          ModelState    `json:"model"`
}

// AgentChoice is an installed agent the home page can choose.
type AgentChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// fakeAgents are the agents the fake reports as installed: id, name, and the
// permission modes LGTMe can pass (Claude Code's as its --help lists them).
var fakeAgents = []struct {
	id, name, opt string
	modes         []string
}{
	{"claude-code", "Claude Code", "", []string{"acceptEdits", "auto", "bypassPermissions", "manual", "dontAsk", "plan"}},
	{"opencode", "OpenCode", "opencode", nil},
}

func (s *Server) overview() AgentOverview {
	o := AgentOverview{ID: "claude-code", Name: s.agent.Name, Fixed: s.opt.AgentFixed, ModeChoice: s.modeChoice,
		PermissionMode: s.agent.PermissionMode, Model: s.modelState("")}
	for _, a := range fakeAgents {
		o.Agents = append(o.Agents, AgentChoice{ID: a.id, Name: a.name})
		if a.opt == s.opt.Agent {
			o.ID, o.Modes = a.id, a.modes
		}
	}
	return o
}

func (s *Server) agentOverview(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overview(), nil
}

func (s *Server) chooseAgent(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Agent string `json:"agent"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opt.AgentFixed {
		return nil, &apiErr{status: http.StatusConflict, code: "agent_fixed", msg: "LGTME_AGENT sets the agent while LGTMe runs"}
	}
	for _, a := range fakeAgents {
		if a.id == req.Agent {
			s.opt.Agent, s.agent.Name, s.agent.PermissionMode, s.modeChoice = a.opt, a.name, "", ""
			return s.overview(), nil
		}
	}
	return nil, &apiErr{status: http.StatusBadRequest, code: "bad_agent", msg: "\"" + req.Agent + "\" isn't an installed agent LGTMe knows"}
}

func (s *Server) chooseMode(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Mode string `json:"mode"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.overview()
	if req.Mode != "" && !slices.Contains(o.Modes, req.Mode) {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_mode", msg: o.Name + " doesn't take the permission mode \"" + req.Mode + "\""}
	}
	s.modeChoice = req.Mode
	return s.overview(), nil
}

func (s *Server) setDefaultModel(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Model string `json:"model"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if req.Model != "" && (len(req.Model) > 200 || !modelNameRE.MatchString(req.Model)) {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_model", msg: "\"" + req.Model + "\" isn't a model name"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := req.Model
	s.modelReqs = append(s.modelReqs, ModelRequest{Model: &m, SetDefault: true})
	s.defModel = req.Model
	return s.overview(), nil
}

// RefuseTerminal makes POST …/terminal answer 409 busy, as when a question
// starts between the UI's last update and the copy.
func (s *Server) RefuseTerminal(refuse bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.terminalBusy = refuse
}

// TerminalCopies is how often the UI reported copying the resume command.
func (s *Server) TerminalCopies() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminals
}

func (s *Server) continueInTerminal(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, _, e := s.pr(r)
	if e != nil {
		return nil, e
	}
	if s.agent.State == "busy" || s.terminalBusy {
		return nil, &apiErr{status: http.StatusConflict, code: "busy", msg: "Wait for the answer to finish, then copy the command again."}
	}
	s.terminals++
	return s.agentFor(k), nil
}
