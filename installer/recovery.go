package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Persist selection only. Tokens, commands, URLs and version checks are
// session-specific. Recovery always performs a fresh plan and confirmation.
type planInput struct {
	favoritesRequest
	ExtraKeys []string `json:"extraKeys"`
}
type checkpoint struct {
	Input     planInput `json:"input"`
	Platform  string    `json:"platform"`
	Arch      string    `json:"arch"`
	Created   int64     `json:"created"`
	Review    string    `json:"review"`
	Completed int       `json:"completed"`
	Total     int       `json:"total"`
}
type recoverySummary struct {
	ID        string `json:"id,omitempty"`
	Created   int64  `json:"created,omitempty"`
	Completed int    `json:"completed,omitempty"`
	Total     int    `json:"total,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (s *session) checkpointPath() string {
	if s.desktop == nil || s.desktop.dir == "" {
		return ""
	}
	return filepath.Join(s.desktop.dir, "pending-plan.json")
}
func (s *session) pending() (checkpoint, recoverySummary) {
	var state checkpoint
	path := s.checkpointPath()
	if path == "" {
		return state, recoverySummary{}
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return state, recoverySummary{}
	}
	info := recoverySummary{ID: digest(raw)}
	if err != nil || len(raw) > 256<<10 || json.Unmarshal(raw, &state) != nil || state.Total < 1 || state.Completed < 0 || state.Completed > state.Total || state.Platform != runtime.GOOS || state.Arch != runtime.GOARCH || !backupID.MatchString(state.Review) {
		info.Error = "Сохранённый план повреждён или создан для другой системы"
		return checkpoint{}, info
	}
	info.Created, info.Completed, info.Total = state.Created, state.Completed, state.Total
	return state, info
}

func (s *session) review(input planInput, resumeID string) (*favoritePlan, error) {
	old, info := s.pending()
	if info.ID != resumeID {
		return nil, fmt.Errorf("сначала проверьте или сбросьте незавершённый план")
	}
	if resumeID != "" {
		if info.Error != "" {
			return nil, fmt.Errorf("%s", info.Error)
		}
		input = old.Input
		for _, id := range input.ExtraKeys {
			if strings.HasPrefix(id, "extra:") {
				continue
			}
			// Never reconstruct a store package from a persisted ID alone.
			_, store, err := loadCatalog(runtime.GOOS, s.run)
			if err != nil {
				return nil, err
			}
			s.store = store
			break
		}
	}
	prefs, err := loadSources()
	if err != nil {
		return nil, err
	}
	plan, err := host(s.run).prepare(input.favoritesRequest, input.ExtraKeys, s.store, prefs)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(plan.Steps)
	if err != nil {
		return nil, err
	}
	state := checkpoint{Input: input, Created: time.Now().Unix(), Platform: runtime.GOOS, Arch: runtime.GOARCH, Review: digest(data)}
	for _, step := range plan.Steps {
		if step.execute != nil {
			state.Total++
		}
	}
	plan.Changed = resumeID != "" && old.Review != state.Review
	plan.checkpoint = state
	plan.checkpointID = resumeID
	return plan, nil
}

// Save before executing the first step, so even a crash during it is safe.
// If an operation fails, keep the input to retry the still missing packages.
func (s *session) checkpointStep(before, success bool) error {
	path := s.checkpointPath()
	p := s.plan
	if path == "" || p == nil || p.checkpoint.Total == 0 {
		return nil
	}
	if _, info := s.pending(); info.ID != p.checkpointID {
		return fmt.Errorf("план на диске изменился, повторите проверку")
	}
	if !before && success {
		p.checkpoint.Completed++
	}
	if p.checkpoint.Completed == p.checkpoint.Total {
		return os.Remove(path)
	}
	raw, err := json.Marshal(p.checkpoint)
	if err != nil {
		return err
	}
	if err = writeAtomic(path, raw, 0600); err != nil {
		return err
	}
	p.checkpointID = digest(raw)
	return nil
}
