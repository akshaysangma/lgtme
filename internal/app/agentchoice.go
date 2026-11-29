package app

import (
	"context"
	"net/http"
	"slices"

	"github.com/akshaysangma/lgtme/internal/agent"
)

// AgentSetting is the setting that holds the chosen agent's harness id.
const AgentSetting = "agent"

// ModeSetting is the setting that holds the permission mode chosen for an
// agent ("" or unset: the CLI's own settings).
func ModeSetting(harness string) string { return "agent.mode." + harness }

// harness is the agent new sessions use: Config.Harness when LGTME_AGENT
// fixed it or nothing else is chosen, else the chosen one. The choice is read
// each time, so `lgtme agent` reaches a running server.
func (a *App) harness() agent.Harness {
	if !a.cfg.AgentFixed {
		if id, err := a.cfg.Store.Setting(context.Background(), AgentSetting); err == nil {
			for _, c := range a.cfg.Harnesses {
				if c.ID() == id {
					return c
				}
			}
		}
	}
	return a.cfg.Harness
}

// useHarness is harness, after loading that agent's saved models and
// dropping each PR's state of the previous agent when the choice changed. It
// takes a.mu, modelMu and each PR's mu, so callers hold none of them.
func (a *App) useHarness() agent.Harness {
	h := a.harness()
	a.harnessMu.Lock()
	switched := a.current != nil && h != nil && a.current.ID() != h.ID()
	a.current = h
	a.harnessMu.Unlock()
	if switched {
		if err := a.loadModelSettings(context.Background(), h); err != nil {
			a.log.Warn("load the agent's model settings", "agent", h.ID(), "err", err)
		}
		a.mu.Lock()
		prs := make([]*prState, 0, len(a.prs))
		for _, ps := range a.prs {
			prs = append(prs, ps)
		}
		a.mu.Unlock()
		for _, ps := range prs {
			ps.mu.Lock()
			ps.modelLoaded, ps.prModel, ps.modelErr = false, nil, ""
			ps.lastSess, ps.lastLoaded = nil, false
			ps.mu.Unlock()
		}
	}
	return h
}

// modeChoice is the permission mode chosen for h ("": the CLI's own settings).
func (a *App) modeChoice(h agent.Harness) string {
	m, _ := a.cfg.Store.Setting(context.Background(), ModeSetting(h.ID()))
	return m
}

// PermissionModes lists the modes h's CLI takes from LGTMe (none: only its
// own settings apply).
func PermissionModes(ctx context.Context, h agent.Harness) []string {
	if ml, ok := h.(agent.ModeLister); ok {
		return ml.PermissionModes(ctx)
	}
	return nil
}

// ChooseAgent makes the agent with harness id the one new questions use.
func (a *App) ChooseAgent(ctx context.Context, id string) (AgentOverview, error) {
	if a.cfg.AgentFixed {
		return AgentOverview{}, errf(http.StatusConflict, "agent_fixed", "LGTME_AGENT sets the agent while LGTMe runs")
	}
	if !slices.ContainsFunc(a.cfg.Harnesses, func(h agent.Harness) bool { return h.ID() == id }) {
		return AgentOverview{}, errf(http.StatusBadRequest, "bad_agent", "%q isn't an installed agent LGTMe knows", id)
	}
	if err := a.cfg.Store.PutSetting(ctx, AgentSetting, id); err != nil {
		return AgentOverview{}, err
	}
	a.useHarness()
	a.publishAgentStates()
	return a.Agent(), nil
}

// ChooseMode sets the permission mode for the current agent ("": its CLI's
// own settings). Open sessions switch on their next question.
func (a *App) ChooseMode(ctx context.Context, mode string) (AgentOverview, error) {
	h := a.useHarness()
	if mode != "" && !slices.Contains(PermissionModes(ctx, h), mode) {
		return AgentOverview{}, errf(http.StatusBadRequest, "bad_mode", "%s doesn't take the permission mode %q", h.Name(), mode)
	}
	var err error
	if mode == "" {
		err = a.cfg.Store.DeleteSetting(ctx, ModeSetting(h.ID()))
	} else {
		err = a.cfg.Store.PutSetting(ctx, ModeSetting(h.ID()), mode)
	}
	if err != nil {
		return AgentOverview{}, err
	}
	a.publishAgentStates()
	return a.Agent(), nil
}
