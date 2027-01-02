package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDSHReleaseConstraints(t *testing.T) {
	for _, q := range []struct {
		pattern, version string
		ok               bool
	}{
		{">=0.2.2-rc.1 <0.3.0-0", "0.3.0-rc.3", false},
		{">=0.2.2-rc.1 <0.3.0-0", "0.2.2-rc.4", true},
		{">=0.3.0-rc.9 <0.4.0-0", "0.3.0-rc.10", true},
		{"0.3.0-rc.3", "0.3.0", false},
		{"0.3.0-rc.3", "0.3.0-rc.3", true},
		{">=0.3.0", "0.3.0-rc.4", false},
		{"?", "0.3.0-rc.3", false},
		{"", "0.3.0-rc.3", true},
		{"", "0.3.0-rc.4", false},
	} {
		m := dshManifest{Name: "example", Version: "1.2.3", Engines: map[string]string{"dsh": q.pattern}}
		if err := m.accepts("example", "1.2.3", q.version); (err == nil) != q.ok {
			t.Fatal(q, err)
		}
	}
}
func TestDSHBeforeAfter(t *testing.T) {
	h := inventoryHome(t)
	t.Setenv("DSH_HOME", filepath.Join(h.home, ".dsh"))
	profile := h.profileFor(dshKey, "").path
	manifest := filepath.Join(filepath.Dir(profile), "node_modules/dsh-free-search/package.json")
	inventoryFile(t, profile, `{"dependencies":{"dsh-ops":"0.5.7","dsh-free-search":"1.0.9"},"dsh":{"profile":{"bundles":["dsh-free-search"]}}}`)
	inventoryFile(t, manifest, `{"name":"dsh-free-search","version":"1.0.9","engines":{"dsh":">=0.3.0-rc.3 <0.4.0-0"}}`)
	calls := 0
	run := func() (string, error) { calls++; return "installed", nil }
	if _, err := h.guardDSH("0.4.0-rc.1", run); err == nil || calls != 0 {
		t.Fatal(calls, err)
	}
	if _, err := h.guardDSH("0.3.0-rc.4", run); err != nil || calls != 1 {
		t.Fatal(calls, err)
	}
	if _, err := h.guardDSH("0.3.0", func() (string, error) {
		inventoryFile(t, profile, `{"dependencies":{"dsh-ops":"0.5.7"},"dsh":{"profile":{"bundles":["dsh-ops"]}}}`)
		return run()
	}); err == nil || !strings.Contains(err.Error(), "обновлён") {
		t.Fatal("failed to report changed plugins", err)
	}
}
func TestDSHNoBlindSuccess(t *testing.T) {
	h := inventoryHome(t)
	t.Setenv("DSH_HOME", filepath.Join(h.home, ".dsh"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h.home, ".config"))
	h.run = func(cmd string, args ...string) (string, error) {
		if args[0] == "--version" {
			return dshTested, nil
		}
		return "", nil
	}
	h.has = func(name string) bool { return name == "dsh" }
	inventoryFile(t, h.profileFor(dshKey, "").path, `{"dependencies":{},"dsh":{"profile":{"bundles":[]}}}`)
	if _, err := h.addDSH("dsh-free-search", "1.0.9", dshTested); err == nil {
		t.Fatal("unconfirmed add")
	}
}

func TestDSHPinnedGitHubAlias(t *testing.T) {
	const alias = "dsh-qwen38-local-qol"
	const pin = "github:Yunado/dsh-qwen-local-qol#v0.4.5"
	m := dshManifest{Name: "dsh-local-qol", Version: "0.4.5", Engines: map[string]string{"dsh": ">=0.3.0-alpha.1 <0.4.0-0"}, PeerDependencies: map[string]string{"@deepseek-ai/dsh-llm": "^0.3.0-alpha.1"}}
	if err := m.accepts(alias, pin, dshTested); err != nil {
		t.Fatal(err)
	}
	if m.accepts(alias, "0.4.5", dshTested) == nil || m.accepts("other", pin, dshTested) == nil || m.accepts(alias, pin, "0.4.0") == nil {
		t.Fatal("unreviewed alias or range accepted")
	}
	m.Version = "0.4.6"
	if m.accepts(alias, pin, dshTested) == nil {
		t.Fatal("unverified alias version accepted")
	}
}
