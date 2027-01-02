package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFavoritesValidation(t *testing.T) {
	var c favoriteCatalog
	if err := json.Unmarshal(catalog, &c); err != nil {
		t.Fatal(err)
	}
	r, err := readRecipes()
	if err != nil {
		t.Fatal(err)
	}
	for id := range c.Presets["rpm:deepseek-harness"] {
		_, automatic := r.DSH[id]
		_, manual := r.DSHManual[id]
		if automatic == manual {
			t.Fatal(id)
		}
	}
	for id := range c.Presets["rpm:pi-desktop"] {
		if len(r.PI[id].SHA256) != 64 || r.PI[id].Version == "" {
			t.Fatal(id)
		}
	}
	for key, id := range r.Windows {
		if _, err := c.validate(favoritesRequest{Selected: []string{key}, Presets: presetSelection(c, key)}); err != nil || !packageID.MatchString(id) {
			t.Fatal(key, id)
		}
	}
	for _, req := range []favoritesRequest{
		{Selected: []string{"rpm:--help"}},
		{Selected: []string{"rpm:deepseek-harness"}},
		{Manual: []string{"rpm:git"}},
		{Selected: []string{"rpm:git", "rpm:git"}},
		{Presets: map[string][]string{"rpm:code": {"sst-dev.opencode"}}},
		{Selected: []string{"rpm:code"}, Presets: map[string][]string{"rpm:code": {"sst-dev.opencode", "sst-dev.opencode"}}},
		{Selected: []string{"rpm:code"}, Presets: map[string][]string{"rpm:code": {"pi.thinkrail"}}},
		{Selected: []string{"extra:freecad"}},
	} {
		if _, err := c.validate(req); err == nil {
			t.Fatal(req)
		}
	}
}

func TestFavoritesRPM(t *testing.T) {
	installed := "git\n"
	count := 0
	machine := target{platform: "linux", fedora: true, arch: "amd64", has: func(s string) bool { return s == "rpm" || s == "pkexec" }, run: func(name string, args ...string) (string, error) {
		if name == "rpm" {
			return installed, nil
		}
		if name == "dnf5" && args[1] == "repoquery" {
			return "jq\ntree\n", nil
		}
		if name != "/usr/bin/pkexec" || strings.Join(args, " ") != "/usr/bin/dnf5 -y install --skip-unavailable jq tree" {
			t.Fatal(name, args)
		}
		count++
		installed += "jq\n"
		return "", nil
	}}
	p, err := machine.plan(favoritesRequest{Selected: []string{"rpm:git", "rpm:tree", "rpm:jq"}, Manual: []string{"local:mathcad15"}})
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 || len(p.Steps) != 3 || p.Steps[0].State != "ready" || p.Steps[1].State != "manual" || p.Steps[2].State != "installed" {
		t.Fatal(p.Steps)
	}
	if _, err = p.Steps[0].execute(); err == nil || !strings.HasSuffix(err.Error(), "tree") || count != 1 {
		t.Fatal(err, count)
	}
	machine.fedora = false
	p, err = machine.plan(favoritesRequest{Selected: []string{"rpm:tree"}})
	if err != nil || p.Steps[0].execute != nil {
		t.Fatal("dnf outside Fedora", err)
	}
}

func TestFavoritesWinGet(t *testing.T) {
	var calls []string
	machine := target{platform: "windows", has: func(s string) bool { return s == "winget" }, run: func(name string, args ...string) (string, error) {
		if name != "winget" {
			t.Fatal(name)
		}
		calls = append(calls, args[0])
		if args[0] == "list" && args[1] == "--source" {
			return "", nil
		}
		if args[2] != "Hibbiki.Chromium" || !slices.Contains(args, "--exact") {
			t.Fatal(args)
		}
		if args[0] == "list" && slices.Contains(calls, "install") {
			return "Chromium Hibbiki.Chromium 140.0.1 winget", nil
		}
		if args[0] == "show" {
			return "Chromium [Hibbiki.Chromium]", nil
		}
		return "", nil
	}}
	p, err := machine.plan(favoritesRequest{Selected: []string{"flatpak:org.chromium.Chromium"}})
	if err != nil || strings.Join(calls, " ") != "list show" {
		t.Fatal(err, calls)
	}
	if _, err = p.Steps[0].execute(); err != nil || strings.Join(calls, " ") != "list show list list install list" {
		t.Fatal(err, calls)
	}
}

func TestFavoritesPlugins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DSH_HOME", filepath.Join(home, ".dsh"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))
	for name, data := range map[string]string{
		".dsh/profiles/desktop/node_modules/dsh-ops/package.json": `{"name":"dsh-ops","version":"0.5.7","engines":{"dsh":">=0.3.0-rc.1 <0.4.0-0"}}`,
		".dsh/profiles/desktop/package.json":                      `{"dependencies":{"dsh-pocket":"2"},"dsh":{"profile":{"bundles":["dsh-ops"]}}}`,
		".pi-desktop/plugins/registry.json":                       `[{"id":"pi.thinkrail","enabled":false},{"id":"pi.web-access","enabled":true}]`,
	} {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	machine := target{platform: "linux", home: home, has: func(s string) bool { return s == "rpm" || s == "dsh" || s == "code" }, run: func(name string, args ...string) (string, error) {
		switch name {
		case "rpm":
			return "code\npi-desktop\ndeepseek-harness", nil
		case "code":
			if args[0] == "--list-extensions" {
				return "SST-Dev.OpenCode\n", nil
			}
		case "dsh":
			if args[0] == "--version" {
				return "0.3.0-rc.3", nil
			}
			if strings.Join(args, " ") == "plugin --profile desktop add dsh-free-search@1.0.9" {
				calls++
				inventoryFile(t, filepath.Join(home, ".dsh/profiles/desktop/package.json"), `{"dependencies":{"dsh-pocket":"2","dsh-free-search":"1.0.9"},"dsh":{"profile":{"bundles":["dsh-ops","dsh-free-search"]}}}`)
				inventoryFile(t, filepath.Join(home, ".dsh/profiles/desktop/node_modules/dsh-free-search/package.json"), `{"name":"dsh-free-search","version":"1.0.9"}`)
				return "", nil
			}
		}
		t.Fatal(name, args)
		return "", nil
	}}
	p, err := machine.plan(favoritesRequest{Selected: []string{"rpm:code", "rpm:pi-desktop"}, Manual: []string{"rpm:deepseek-harness"}, Presets: map[string][]string{
		"rpm:deepseek-harness": {"dsh-pocket", "dsh-ops", "dsh-free-search", "dsh-planning-with-files"},
		"rpm:pi-desktop":       {"pi.thinkrail", "pi.web-access"},
		"rpm:code":             {"sst-dev.opencode"},
	}})
	if err != nil || calls != 0 {
		t.Fatal(err, calls)
	}
	counts := map[string]int{}
	for _, step := range p.Steps {
		counts[step.State]++
		if step.execute != nil {
			if _, err := step.execute(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if counts["installed"] != 6 || counts["manual"] != 3 || calls != 1 {
		t.Fatal(counts, calls)
	}
}

func TestVerifiedPayload(t *testing.T) {
	if verifyCopy(io.Discard, strings.NewReader("bad"), strings.Repeat("0", 64)) == nil {
		t.Fatal("accepted wrong digest")
	}
	home := t.TempDir()
	r, err := readRecipes()
	if err != nil {
		t.Fatal(err)
	}
	a := r.PI["pi.thinkrail"]
	path := filepath.Join(home, "My Fedora", "PI Desktop", "pi.thinkrail-"+a.Version+".piplug")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = preparePI(home, "pi.thinkrail", a); err == nil {
		t.Fatal("accepted wrong package")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
		t.Fatal(err, string(data))
	}
}

func TestFavoriteReviewOrder(t *testing.T) {
	calls := 0
	p := &favoritePlan{Token: "one"}
	p.add("manual", "", nil)
	p.add("first", "", func() (string, error) { calls++; return "", fmt.Errorf("failed") })
	p.add("next", "", func() (string, error) { calls++; return "done", nil })
	p.add("canceled", "", func() (string, error) { calls++; return "", fmt.Errorf("tree: %w", errAuthCanceled) })
	s := &session{host: "127.0.0.1:8080", path: "/session/", plan: p}
	post := func(path, body string) string {
		origin := "http://" + s.host
		req := httptest.NewRequest("POST", origin+s.path+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		return w.Body.String()
	}
	for _, tc := range []struct {
		token       string
		index, want int
	}{{"bad", 1, 0}, {"one", 0, 0}, {"one", 2, 0}, {"one", 1, 1}, {"one", 1, 1}, {"one", 2, 2}, {"one", 2, 2}} {
		out := post("favorites-step", fmt.Sprintf(`{"token":"%s","index":%d}`, tc.token, tc.index))
		if calls != tc.want {
			t.Fatal(tc, out)
		}
	}
	if out := post("favorites-step", `{"token":"one","index":3}`); calls != 3 || !strings.Contains(out, `"canceled":true`) {
		t.Fatal(out)
	}
	if out := post("favorites-plan", `{"selected":["rpm:unknown"]}`); s.plan != nil || !strings.Contains(out, "error") {
		t.Fatal(out)
	}
}

func presetSelection(c favoriteCatalog, key string) map[string][]string {
	if _, ok := c.Presets[key]; ok {
		return map[string][]string{key: {}}
	}
	return nil
}
