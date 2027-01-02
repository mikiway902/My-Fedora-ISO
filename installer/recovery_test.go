package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRecoverFreshPlan(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("HOME", dir)
	s := session{desktop: &desktop{dir: dir}, run: func(name string, args ...string) (string, error) {
		t.Fatalf("unexpected command %s %v", name, args)
		return "", nil
	}}
	pick := planInput{favoritesRequest: favoritesRequest{Manual: []string{"local:mathcad15"}}}
	p := &favoritePlan{Token: "must-not-persist", checkpoint: checkpoint{Input: pick, Total: 2, Platform: runtime.GOOS, Arch: runtime.GOARCH, Review: digest([]byte("previous"))}}
	s.plan = p
	if _, info := s.pending(); info.ID != "" {
		t.Fatal("preview was persisted")
	}
	if err := s.checkpointStep(true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.checkpointStep(false, true); err != nil {
		t.Fatal(err)
	}
	if err := s.checkpointStep(true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.checkpointStep(false, false); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(s.checkpointPath())
	if err != nil || strings.Contains(string(saved), p.Token) {
		t.Fatal(err, string(saved))
	}
	restart := session{desktop: &desktop{dir: dir}, run: s.run}
	_, info := restart.pending()
	if info.ID == "" || info.Completed != 1 || info.Total != 2 || info.Error != "" {
		t.Fatal(info)
	}
	if _, err := restart.review(pick, ""); err == nil {
		t.Fatal("clobbered previous plan")
	}
	newPlan, err := restart.review(planInput{}, info.ID)
	if err != nil || !newPlan.Changed || newPlan.Token == p.Token || len(newPlan.Steps) != 1 || newPlan.Steps[0].State != "manual" {
		t.Fatal(err, newPlan)
	}
	if err = s.checkpointStep(false, true); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(s.checkpointPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = restart.review(pick, info.ID); err == nil {
		t.Fatal("accepted stale resume")
	}
}
func TestRecoverRechecksInventory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux PATH fixture")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "rpm"), []byte(""), 0700); err != nil {
		t.Fatal(err)
	}
	runs := 0
	s := session{desktop: &desktop{dir: dir}, run: func(name string, args ...string) (string, error) {
		if name != "rpm" || args[0] != "-qa" {
			t.Fatal(name, args)
		}
		runs++
		return "tree\t1.1.0\n", nil
	}}
	cp := checkpoint{Input: planInput{favoritesRequest: favoritesRequest{Selected: []string{"rpm:tree"}}}, Total: 1, Platform: runtime.GOOS, Arch: runtime.GOARCH, Review: digest(nil)}
	data, _ := json.Marshal(cp)
	if err := os.WriteFile(s.checkpointPath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := s.review(planInput{}, digest(data))
	if err != nil || runs != 1 || len(plan.Steps) != 1 || plan.Steps[0].State != "installed" || plan.Steps[0].execute != nil {
		t.Fatal(err, runs, plan)
	}
	cp.Input.Selected = []string{"rpm:--bad"}
	if err = writeJSON(s.checkpointPath(), cp); err != nil {
		t.Fatal(err)
	}
	_, info := s.pending()
	if _, err = s.review(planInput{}, info.ID); err == nil || runs != 1 {
		t.Fatal("accepted injected ID")
	}
}
