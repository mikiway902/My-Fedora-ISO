package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type favoritesRequest struct {
	Selected []string            `json:"selected"`
	Manual   []string            `json:"manual"`
	Presets  map[string][]string `json:"presets"`
}
type favoriteCatalog struct {
	Groups         map[string]map[string]string
	FormerlyManual []string
	Manual         []string
	Presets        map[string]map[string]string
}

func (c favoriteCatalog) validate(req favoritesRequest) (map[string]string, error) {
	names := map[string]string{}
	for _, group := range c.Groups {
		for id, label := range group {
			names[id] = label
		}
	}
	selected := map[string]string{}
	for _, id := range append(slices.Clone(req.Selected), req.Manual...) {
		if names[id] == "" || selected[id] != "" || (slices.Contains(c.Manual, id) != slices.Contains(req.Manual, id) && !slices.Contains(c.FormerlyManual, id)) {
			return nil, fmt.Errorf("неверный список программ")
		}
		selected[id] = names[id]
	}
	for id := range selected {
		if _, ok := c.Presets[id]; ok && req.Presets[id] == nil {
			return nil, fmt.Errorf("не указан выбор плагинов для %s", selected[id])
		}
	}
	for parent, plugins := range req.Presets {
		if selected[parent] == "" || c.Presets[parent] == nil {
			return nil, fmt.Errorf("отсутствует приложение для плагинов")
		}
		seen := map[string]bool{}
		for _, id := range plugins {
			if c.Presets[parent][id] == "" || seen[id] {
				return nil, fmt.Errorf("неизвестный или повторный плагин")
			}
			seen[id] = true
		}
	}
	return selected, nil
}

type action func() (string, error)
type favoriteStep struct {
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	State   string `json:"state"`
	execute action
}
type favoritePlan struct {
	checkpoint   checkpoint
	checkpointID string
	Changed      bool           `json:"changed,omitempty"`
	Token        string         `json:"token"`
	Steps        []favoriteStep `json:"steps"`
}

func (p *favoritePlan) add(title, detail string, fn action) {
	state := "ready"
	if fn == nil {
		state = "manual"
	}
	p.Steps = append(p.Steps, favoriteStep{title, detail, state, fn})
}
func (p *favoritePlan) installed(title string) {
	p.Steps = append(p.Steps, favoriteStep{title, "Уже установлено", "installed", nil})
}

type target struct {
	platform, arch, home, native string
	fedora, gnome                bool
	run                          runner
	has                          func(string) bool
}

func host(run runner) target {
	home, _ := os.UserHomeDir()
	release, _ := os.ReadFile("/etc/os-release")
	_, atomic := os.Stat("/run/ostree-booted")
	has := func(name string) bool { _, err := exec.LookPath(name); return err == nil }
	return target{runtime.GOOS, runtime.GOARCH, home, nativeManager(string(release), !os.IsNotExist(atomic)),
		(strings.Contains("\n"+string(release), "\nID=fedora\n") || strings.Contains("\n"+string(release), "\nID=\"fedora\"\n")) && os.IsNotExist(atomic) && has("dnf5") && has("pkexec"),
		has("gnome-extensions") && strings.Contains(strings.ToLower(os.Getenv("XDG_CURRENT_DESKTOP")), "gnome"),
		run, has}
}

func (t target) plan(req favoritesRequest) (*favoritePlan, error) {
	return t.prepare(req, nil, nil, sourcePrefs{})
}
func (t target) prepare(req favoritesRequest, extras []string, store map[string]extra, pref sourcePrefs) (*favoritePlan, error) {
	var c favoriteCatalog
	if err := json.Unmarshal(catalog, &c); err != nil {
		return nil, err
	}
	names, err := c.validate(req)
	if err != nil {
		return nil, err
	}
	db, err := sourcesFor(t)
	if err != nil {
		return nil, err
	}
	for _, raw := range extras {
		key := raw
		if e, ok := store[raw]; ok {
			src, id := "flatpak", e.Flatpak
			if t.platform == "windows" {
				src, id = "winget", e.Winget
			}
			key = db.keyFor(src, id)
			if db.Apps[key] == nil {
				db.Apps[key] = route{src: id}
				db.Titles[key] = id
			}
		} else if !strings.HasPrefix(raw, "extra:") || db.Titles[raw] == "" {
			return nil, fmt.Errorf("обновите каталог")
		}
		if names[key] != "" {
			return nil, fmt.Errorf("повторный выбор")
		}
		names[key] = db.Titles[key]
	}
	resolver := newResolver(t, db, pref, names)
	r, err := readRecipes()
	if err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	if t.home == "" && (len(req.Presets) > 0 || (t.platform == "linux" && (names["profile:python-tools"] != "" || names["npm:rea-agents"] != "" || names["cli:opencode"] != ""))) {
		return nil, fmt.Errorf("не удалось определить домашний каталог")
	}
	p := &favoritePlan{Token: hex.EncodeToString(nonce[:]), Steps: []favoriteStep{}}
	linux := t.platform == "linux"
	blocked := map[string]bool{}
	skip := func(key string, err error) {
		blocked[key] = true
		p.add(names[key], err.Error(), nil)
	}
	var rpmKeys []string
	var rpmNotes []string
	var rpms []string
	var keys []string
	for key := range names {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		title := names[key]
		kind, id, _ := strings.Cut(key, ":")
		manual := slices.Contains(c.Manual, key)
		if linux && kind == "gnome" {
			t.planExtension(p, title, id)
			continue
		}
		if key == ruKey {
			live, e := t.ruInstalled()
			if e != nil {
				skip(key, e)
				continue
			}
			if live != "" {
				p.installed(title)
				continue
			}
			_, a := t.ruPackage()
			p.add(title, "rudesktop.ru · "+a.Version+" · SHA256 · Polkit · "+ruWarning, func() (string, error) { return t.installRu("", false) })
			continue
		}
		if linux && (kind == "rpm" || kind == "flatpak") {
			inventory, invErr := resolver.inventory(kind)
			if invErr == nil && inventory[id] != "" {
				label := "RPM"
				if kind == "flatpak" {
					label = "Flatpak"
				}
				detail := "Уже установлено · " + label + " · " + id
				if kind == "rpm" {
					if note, ok := asconStatus(id, inventory); note != "" {
						detail += " · " + inventory[id] + " · " + note
						if !ok {
							p.add(title, detail, nil)
							continue
						}
					}
				}
				p.Steps = append(p.Steps, favoriteStep{title, detail, "installed", nil})
				continue
			}
			// Standalone bundles have no alternate route for the resolver to check.
			if invErr != nil && len(t.choices(db.Apps[key], sourcePrefs{}, key)) == 0 {
				skip(key, invErr)
				continue
			}
		}
		if linux && ((kind == "cli" && t.has(mapCommand(id))) || (key == "rpm:code" && t.has("code"))) {
			p.installed(title)
			continue
		}
		if manual {
			if key == "local:mathcad15" && t.hasMathcad() {
				p.add(title, "Найден ярлык Wine. Установку и лицензию проверьте в Mathcad.", nil)
				continue
			}
			hint := map[string]string{
				"rpm:ascon-kompas-study-v25":     "Понадобятся учебный дистрибутив АСКОН v25 и его зависимости. Активируйте лицензию в КОМПАС-3D.",
				"rpm:ascon-polynom-library-24.0": "Используйте пакет АСКОН ПОЛИНОМ 24.0 вместе с ascon-commons-24.0. Сверьте версию с дистрибутивом КОМПАС-3D.",
				"local:mathcad15":                "Нужны ваш дистрибутив Mathcad 15 и лицензия. Используйте отдельное окружение Wine или Bottles.",
			}[key]
			if hint == "" {
				hint = "Установите вручную из своего источника"
			}
			p.add(title, hint, nil)
			continue
		}
		if len(t.choices(db.Apps[key], sourcePrefs{}, key)) > 0 {
			existing, err := resolver.existing(key)
			if err != nil {
				skip(key, err)
				continue
			}
			if existing != "" {
				p.Steps = append(p.Steps, favoriteStep{title, "Уже установлено · " + existing, "installed", nil})
				continue
			}
			src, detail, err := resolver.resolve(key)
			if err != nil {
				skip(key, err)
				continue
			}
			if src == "rpm" {
				rpmKeys = append(rpmKeys, key)
				if strings.Contains(detail, "Пропущено") {
					rpmNotes = append(rpmNotes, title+" · "+detail)
				}
				continue
			}
			p.add(title, detail, func() (string, error) { return t.installSource(db, key, src) })
			continue
		}
		if linux && releaseRepos[key] != "" {
			p.add(title, "Нет сборки для этой системы и архитектуры", nil)
			continue
		}
		if !linux {
			p.add(title, "Нет настроенного источника для Windows", nil)
			continue
		}
		switch {
		case kind == "flatpak":
			if !t.has("flatpak") {
				p.add(title, "Требуется Flatpak", nil)
				continue
			}
			if strings.HasPrefix(id, "ai.storyteller.") || id == "io.tangencylabs.solidcraft" || id == "cz.viceverse.serein" {
				pin := r.Packages[id]
				if pin.URL == "" || t.arch != "amd64" {
					p.add(title, "Для этой сборки нет проверенного пакета", nil)
					continue
				}
				p.verified(title, "Flatpak · GitHub Releases · "+pin.Version+" · SHA256", pin, func() (string, error) { return bundleInstall(id, pin, t.run) })
			} else {
				p.add(title, "Нет подходящей сборки Flatpak", nil)
			}
		case key == "cli:opencode" && t.arch == "amd64" && r.Packages[id].URL != "":
			p.verified(title, "GitHub Releases · SHA256 · ~/.local/bin", r.Packages[id], func() (string, error) { return installOpenCode(t.home, r.Packages[id]) })
		case key == "npm:rea-agents":
			if t.has("rea-agents") || t.npmInstalled("rea-agents") {
				p.installed(title)
				continue
			}
			if !t.has("npm") && (!t.fedora || names["rpm:nodejs22-npm"] == "" || blocked["rpm:nodejs22-npm"]) {
				p.add(title, "Установите npm или выберите npm для Node.js 22", nil)
				continue
			}
			p.add(title, "npm · пользовательский каталог ~/.local", func() (string, error) {
				_, err := t.run("npm", "install", "--global", "--prefix", filepath.Join(t.home, ".local"), "--engine-strict", "--registry=https://registry.npmjs.org", "rea-agents")
				return "Установлено", err
			})
		case key == "profile:python-tools":
			dir := filepath.Join(t.home, ".local", "share", "my-fedora", "python-tools")
			_, systemErr := os.Stat("/usr/share/my-fedora/python-tools/bin/python")
			if _, err := os.Stat(filepath.Join(dir, ".installed")); err == nil || systemErr == nil {
				p.installed(title)
				continue
			}
			if _, err := os.Lstat(dir); err == nil {
				p.add(title, "Окружение уже существует. Проверьте его вручную в "+dir, nil)
				continue
			}
			if !t.has("python3.14") {
				if !t.fedora {
					p.add(title, "Нужен Python 3.14", nil)
					continue
				}
				if _, err := resolver.inventory("rpm"); err != nil {
					skip(key, err)
					continue
				}
				rpms = append(rpms, "python3.14")
			}
			p.add(title, "PyPI · отдельное окружение Python 3.14", func() (string, error) { return installPython(t.home, t.run) })
		case key == "rpm:dotnet-sdk-8.0":
			p.add(title, "Проверьте источник вручную. В основных репозиториях Fedora 45 такого RPM нет.", nil)
		case kind == "rpm":
			if !t.fedora {
				p.add(title, "Нужна обычная Fedora с DNF5 и Polkit", nil)
				continue
			}
			if a := r.Packages[id]; a.URL != "" {
				if t.arch != "amd64" {
					p.add(title, "RPM только для x86-64", nil)
					continue
				}
				p.verified(title, "RPM · GitHub Releases · SHA256 · Polkit", a, func() (string, error) {
					return temporary(func(dir string) (string, error) {
						file := filepath.Join(dir, id+".rpm")
						if err := download(a, file); err != nil {
							return "", err
						}
						_, err := t.run("/usr/bin/pkexec", "/usr/bin/dnf5", "-y", "install", file)
						if err != nil {
							return "", err
						}
						_, err = t.run("rpm", "-q", id)
						return "Установлено", err
					})
				})
			} else {
				p.add(title, "Нет подходящего источника для системы", nil)
			}
		default:
			p.add(title, "Установите вручную из своего источника", nil)
		}
	}
	if len(rpms)+len(rpmKeys) > 0 {
		ids := slices.Clone(rpms)
		for _, k := range rpmKeys {
			ids = append(ids, db.Apps[k]["rpm"])
		}
		slices.Sort(ids)
		detail := "DNF5 · Polkit · подключённые репозитории\n" + strings.Join(ids, ", ")
		if len(rpmNotes) > 0 {
			detail += "\n" + strings.Join(rpmNotes, "\n")
		}
		step := favoriteStep{fmt.Sprintf("Пакеты Fedora (%d)", len(ids)), detail, "ready", func() (string, error) {
			live := newResolver(t, db, pref, names)
			missing := slices.Clone(rpms)
			var skipped []error
			for _, k := range rpmKeys {
				have, err := live.existing(k)
				if err != nil {
					skipped = append(skipped, fmt.Errorf("%s · %w", names[k], err))
					continue
				}
				if have == "" {
					missing = append(missing, db.Apps[k]["rpm"])
				}
			}
			if len(missing) == 0 {
				return "Уже установлено", errors.Join(skipped...)
			}
			slices.Sort(missing)
			status, installErr := installRPMs(missing, t.run)
			if len(skipped) > 0 && installErr == nil {
				return "", fmt.Errorf("Установлены %s. Пропущены %w", strings.Join(missing, ", "), errors.Join(skipped...))
			}
			return status, errors.Join(append(skipped, installErr)...)
		}}
		p.Steps = append([]favoriteStep{step}, p.Steps...)
	}
	for _, parent := range keys {
		if blocked[parent] {
			continue
		}
		ids := slices.Clone(req.Presets[parent])
		slices.Sort(ids)
		t.plugins(p, r, parent, ids, names[parent], c.Presets[parent])
	}
	return p, nil
}

func (t target) npmInstalled(id string) bool {
	roots := []string{filepath.Join(t.home, ".local", "lib", "node_modules")}
	if t.has("npm") {
		if out, err := t.run("npm", "root", "-g"); err == nil && filepath.IsAbs(strings.TrimSpace(out)) {
			roots = append(roots, strings.TrimSpace(out))
		}
	}
	for _, root := range roots {
		if _, err := os.Stat(filepath.Join(root, id, "package.json")); err == nil {
			return true
		}
	}
	return false
}

func mapCommand(id string) string {
	if id == "ripgrep" {
		return "rg"
	}
	return id
}

func installRPMs(packages []string, run runner) (string, error) {
	args := append([]string{"/usr/bin/dnf5", "-y", "install", "--skip-unavailable"}, packages...)
	if _, err := run("/usr/bin/pkexec", args...); err != nil {
		return "", err
	}
	out, err := run("rpm", "-qa", "--qf", "%{NAME}\\n")
	if err != nil {
		return "", err
	}
	var missing []string
	names := strings.Fields(out)
	for _, id := range packages {
		if !slices.Contains(names, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return "", fmt.Errorf("не установлены из подключённых репозиториев: %s", strings.Join(missing, ", "))
	}
	return "Установка проверена", nil
}
