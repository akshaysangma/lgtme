package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/store"
)

// Where the model picker's choices live: LGTMe's default model per agent
// (settings "model.default.<harness>"), the models an agent last listed
// ("models.<harness>", so the menu has them before the first question after
// a restart), and each PR's own choice (pr_models). "mode.<harness>" is the
// permission mode the agent last reported, for the home page.
func defaultModelKey(harness string) string { return "model.default." + harness }
func catalogKey(harness string) string      { return "models." + harness }
func modeKey(harness string) string         { return "mode." + harness }

// ModelState is what the model picker shows for a PR.
type ModelState struct {
	// Model is what the next question uses ("" = the agent's own default).
	Model string `json:"model"`
	// Source says where Model comes from: "pr" (chosen for this PR), "env"
	// (LGTME_AGENT_MODEL), "default" (LGTMe's saved default) or "agent"
	// (nothing chosen: the agent's own default).
	Source string `json:"source"`
	// Default is LGTMe's saved default for this agent ("" = the agent's own).
	Default string `json:"default"`
	// Env is LGTME_AGENT_MODEL; while set it replaces the saved default.
	Env string `json:"env,omitempty"`
	// AgentDefault is the agent's own default model, if it reported it.
	AgentDefault string `json:"agentDefault,omitempty"`
	// Active is the model the open session reports using.
	Active    string        `json:"active,omitempty"`
	Available []agent.Model `json:"available"`
	Custom    bool          `json:"custom"`           // other names may be typed in
	Switch    string        `json:"switch,omitempty"` // live | resume | new | none
	// ResumeKeepsModel: with no model named, a resumed conversation keeps the
	// one it last used (Claude Code), so "the agent's own default" only
	// switches back when AgentDefault is known.
	ResumeKeepsModel bool `json:"resumeKeepsModel,omitempty"`
	// Error is why the last switch or answer failed because of the model.
	Error string `json:"error,omitempty"`
}

// catalog is the stored form of agent.Models.
type catalog struct {
	Available []agent.Model `json:"available,omitempty"`
	Default   string        `json:"default,omitempty"`
	Custom    bool          `json:"custom,omitempty"`
	Switch    string        `json:"switch,omitempty"`
}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]*$`)

func checkModel(m string) error {
	if len(m) > 200 || m != "" && !modelName.MatchString(m) {
		return errf(http.StatusBadRequest, "bad_model", "%q isn't a model name: use letters, digits and . _ - : / @ + [ ]", m)
	}
	return nil
}

// loadModelSettings reads the saved default and catalog for h.
func (a *App) loadModelSettings(ctx context.Context, h agent.Harness) error {
	if h == nil {
		return nil // no agent (some tests)
	}
	id := h.ID()
	def, err := a.cfg.Store.Setting(ctx, defaultModelKey(id))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var cat catalog
	if b, err := a.cfg.Store.Setting(ctx, catalogKey(id)); err == nil {
		_ = json.Unmarshal([]byte(b), &cat)
	}
	mode, _ := a.cfg.Store.Setting(ctx, modeKey(id))
	a.modelMu.Lock()
	a.defModel, a.catalog, a.mode = def, cat, mode
	a.modelMu.Unlock()
	return nil
}

// ensurePRModel loads the PR's model choice once.
func (a *App) ensurePRModel(ctx context.Context, ps *prState) error {
	ps.mu.Lock()
	loaded := ps.modelLoaded
	ps.mu.Unlock()
	if loaded {
		return nil
	}
	m, ok, err := a.cfg.Store.PRModel(ctx, ps.key, a.harness().ID())
	if err != nil {
		return err
	}
	ps.mu.Lock()
	if !ps.modelLoaded {
		ps.modelLoaded = true
		if ok {
			ps.prModel = &m
		}
	}
	ps.mu.Unlock()
	return nil
}

// chosen resolves the model for a PR: its own choice, then
// LGTME_AGENT_MODEL, then the saved default, then the agent's own default.
func (a *App) chosen(prModel *string, def string) (model, source string) {
	switch {
	case prModel != nil:
		return *prModel, "pr"
	case a.cfg.Model != "":
		return a.cfg.Model, "env"
	case def != "":
		return def, "default"
	}
	return "", "agent"
}

// models merges what the harness, the stored catalog and the open session
// (sess may be nil) know.
func (a *App) models(sess agent.Session) (agent.Models, bool) {
	a.modelMu.Lock()
	cat := a.catalog
	a.modelMu.Unlock()
	m := agent.Models{Available: cat.Available, Default: cat.Default, Custom: cat.Custom, Switch: cat.Switch}
	if ml, ok := a.harness().(agent.ModelLister); ok {
		m = ml.Models()
	} else if len(m.Available) == 0 && m.Switch == "" {
		m.Custom = true // nothing known yet: a name can still be typed
	}
	ml, live := sess.(agent.ModelLister)
	if !live {
		return m, false
	}
	l := ml.Models()
	if len(l.Available) > 0 {
		m.Available = l.Available
	}
	if l.Default != "" {
		m.Default = l.Default
	}
	if l.Switch != "" {
		m.Switch = l.Switch
	}
	m.Custom, m.Current = l.Custom, l.Current
	m.ResumeKeepsModel = m.ResumeKeepsModel || l.ResumeKeepsModel
	return m, true
}

// wantedModel is the model to give the agent for a PR's next question. The
// agent's own default is named explicitly when the agent reported it: a
// resumed session may still be on another model.
func (a *App) wantedModel(ps *prState) string {
	ps.mu.Lock()
	pm, sess := ps.prModel, ps.sess
	ps.mu.Unlock()
	a.modelMu.Lock()
	def := a.defModel
	a.modelMu.Unlock()
	m, _ := a.chosen(pm, def)
	if m == "" {
		ms, _ := a.models(sess)
		m = ms.Default
	}
	return m
}

// modelStateLocked builds the picker's state; ps.mu is held.
func (a *App) modelStateLocked(ps *prState) *ModelState {
	return a.modelState(ps.prModel, ps.sess, ps.modelErr)
}

// modelState builds the picker's state for a PR's choice (nil: none) and
// open session (nil: none).
func (a *App) modelState(prModel *string, sess agent.Session, modelErr string) *ModelState {
	a.modelMu.Lock()
	def := a.defModel
	a.modelMu.Unlock()
	ms, live := a.models(sess)
	model, source := a.chosen(prModel, def)
	st := &ModelState{Model: model, Source: source, Default: def, Env: a.cfg.Model, AgentDefault: ms.Default,
		Available: ms.Available, Custom: ms.Custom, Switch: ms.Switch, ResumeKeepsModel: ms.ResumeKeepsModel, Error: modelErr}
	if live {
		st.Active = ms.Current
	}
	if st.Available == nil {
		st.Available = []agent.Model{}
	}
	return st
}

// noteModels keeps what h's session reported about its models, so the menu
// lists them before the next session opens (and after a restart). Another
// agent may have been chosen meanwhile: its menu is left alone.
func (a *App) noteModels(h agent.Harness, sess agent.Session) {
	if _, static := h.(agent.ModelLister); static || h.ID() != a.harness().ID() {
		return
	}
	ml, ok := sess.(agent.ModelLister)
	if !ok {
		return
	}
	l := ml.Models()
	a.modelMu.Lock()
	cat := a.catalog
	if len(l.Available) > 0 {
		cat.Available = l.Available
	}
	if l.Default != "" {
		cat.Default = l.Default
	}
	if l.Switch != "" {
		cat.Switch = l.Switch
	}
	cat.Custom = l.Custom
	old, _ := json.Marshal(a.catalog)
	b, _ := json.Marshal(cat)
	changed := string(old) != string(b)
	a.catalog = cat
	a.modelMu.Unlock()
	if changed {
		if err := a.cfg.Store.PutSetting(context.Background(), catalogKey(h.ID()), string(b)); err != nil {
			a.log.Warn("save model list", "err", err)
		}
	}
}

// noteMode keeps the permission mode h's session reported, for the home
// page, unless another agent was chosen meanwhile.
func (a *App) noteMode(h agent.Harness, sess agent.Session) {
	mr, ok := sess.(agent.ModeReporter)
	if !ok || h.ID() != a.harness().ID() {
		return
	}
	m := mr.PermissionMode()
	a.modelMu.Lock()
	changed := m != "" && m != a.mode
	if changed {
		a.mode = m
	}
	a.modelMu.Unlock()
	if changed {
		if err := a.cfg.Store.PutSetting(context.Background(), modeKey(h.ID()), m); err != nil {
			a.log.Warn("save permission mode", "err", err)
		}
	}
}

// AgentOverview is the home page's Agent card.
type AgentOverview struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Agents are the installed agents that can be chosen; Fixed: LGTME_AGENT
	// sets the agent.
	Agents []AgentChoice `json:"agents"`
	Fixed  bool          `json:"fixed,omitempty"`
	// Modes are the permission modes the agent's CLI takes from LGTMe;
	// ModeChoice is the chosen one ("": the CLI's own settings).
	Modes      []string `json:"modes,omitempty"`
	ModeChoice string   `json:"modeChoice,omitempty"`
	// PermissionMode is the mode the agent reported last ("" before its first
	// session).
	PermissionMode string `json:"permissionMode,omitempty"`
	// Model is the picker's state with no PR: Model is what PRs that don't
	// choose one use.
	Model *ModelState `json:"model"`
}

// AgentChoice is an agent that can be chosen.
type AgentChoice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Agent describes the agent for the home page.
func (a *App) Agent() AgentOverview {
	h := a.useHarness()
	a.modelMu.Lock()
	mode := a.mode
	a.modelMu.Unlock()
	hs := a.cfg.Harnesses
	if len(hs) == 0 {
		hs = []agent.Harness{h}
	}
	agents := make([]AgentChoice, len(hs))
	for i, c := range hs {
		agents[i] = AgentChoice{ID: c.ID(), Name: c.Name()}
	}
	return AgentOverview{ID: h.ID(), Name: h.Name(), Agents: agents, Fixed: a.cfg.AgentFixed,
		Modes: PermissionModes(context.Background(), h), ModeChoice: a.modeChoice(h),
		PermissionMode: mode, Model: a.modelState(nil, nil, "")}
}

// SetDefaultModel saves LGTMe's default model for the agent ("" = the
// agent's own default), as the PR page's "Use as default" does.
func (a *App) SetDefaultModel(ctx context.Context, model string) (AgentOverview, error) {
	if err := checkModel(model); err != nil {
		return AgentOverview{}, err
	}
	if err := a.saveDefaultModel(ctx, model); err != nil {
		return AgentOverview{}, err
	}
	a.publishAgentStates()
	return a.Agent(), nil
}

func (a *App) saveDefaultModel(ctx context.Context, model string) error {
	key := defaultModelKey(a.harness().ID())
	var err error
	if model == "" {
		err = a.cfg.Store.DeleteSetting(ctx, key)
	} else {
		err = a.cfg.Store.PutSetting(ctx, key, model)
	}
	if err != nil {
		return err
	}
	a.modelMu.Lock()
	a.defModel = model
	a.modelMu.Unlock()
	return nil
}

func (a *App) setModelErr(ps *prState, msg string) {
	ps.mu.Lock()
	ps.modelErr = msg
	ps.mu.Unlock()
}

// ChooseModel sets the model for a PR: model nil follows the default, ""
// is the agent's own default. With setDefault, model also becomes LGTMe's
// default for this agent and the PR follows it (unless LGTME_AGENT_MODEL,
// which replaces the default, is set: then the PR keeps model as its own).
// A question already running finishes on its model; the next one switches.
func (a *App) ChooseModel(ctx context.Context, ref github.PRRef, model *string, setDefault bool) (AgentInfo, error) {
	if model != nil {
		if err := checkModel(*model); err != nil {
			return AgentInfo{}, err
		}
	}
	if setDefault && model == nil {
		return AgentInfo{}, errf(http.StatusBadRequest, "bad_model", "Pick a model to use as the default")
	}
	ps, err := a.loaded(ctx, ref, "")
	if err != nil {
		return AgentInfo{}, err
	}
	if err := a.ensurePRModel(ctx, ps); err != nil {
		return AgentInfo{}, err
	}
	id := a.harness().ID()
	st := a.cfg.Store
	if setDefault {
		if err := a.saveDefaultModel(ctx, *model); err != nil {
			return AgentInfo{}, err
		}
		if a.cfg.Model == "" {
			model = nil
		}
	}
	if model == nil {
		err = st.DeletePRModel(ctx, ps.key, id)
	} else {
		err = st.PutPRModel(ctx, ps.key, id, *model)
	}
	if err != nil {
		return AgentInfo{}, err
	}
	ps.mu.Lock()
	ps.prModel, ps.modelErr = model, ""
	ps.mu.Unlock()
	if setDefault {
		a.publishAgentStates() // other PRs may follow the default
	} else {
		ps.hub.publish("agent.state", a.agentInfo(ps))
	}
	return a.agentInfo(ps), nil
}

// publishAgentStates announces the agent state of every loaded PR.
func (a *App) publishAgentStates() {
	a.mu.Lock()
	prs := make([]*prState, 0, len(a.prs))
	for _, ps := range a.prs {
		prs = append(prs, ps)
	}
	a.mu.Unlock()
	for _, ps := range prs {
		ps.mu.Lock()
		loaded := ps.meta != nil
		ps.mu.Unlock()
		if loaded {
			ps.hub.publish("agent.state", a.agentInfo(ps))
		}
	}
}
