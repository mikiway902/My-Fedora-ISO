package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Source IDs and package names come exclusively from the embedded catalogs
// or a current manager listing. Preferences can only reorder those IDs.
type route map[string]string
type routes map[string]route
type sourceCatalog struct {
	Apps   routes
	Titles map[string]string
	Pins   map[string]map[string]map[string]artifact
}
type choice struct {
	First         string `json:"first,omitempty"`
	Strict        bool   `json:"strict,omitempty"`
	VendorAuto    bool   `json:"vendorAuto,omitempty"`
	ManualUpdates bool   `json:"manualUpdates,omitempty"`
}
type sourcePrefs struct {
	First string            `json:"first,omitempty"`
	Apps  map[string]choice `json:"apps"`
}

var sourceNames = map[string]string{"ghrpm": "RPM · GitHub", "ghdeb": "DEB · GitHub", "canary": "Flatpak · Canary", "discord": "Discord Stable", "rpm": "RPM · DNF5", "apt": "APT", "pacman": "Pacman", "zypper": "Zypper", "flatpak": "Flathub", "deb": "DEB", "appimage": "AppImage", "winget": "WinGet", "scoop": "Scoop", "exe": "EXE", "msi": "MSI", "aur": "AUR"}

func sourcesFor(t target) (sourceCatalog, error) {
	c := sourceCatalog{Titles: map[string]string{}}
	for path, to := range map[string]any{"sources.json": &c.Apps, "downloads.json": &c.Pins} {
		raw, err := assets.ReadFile("data/" + path)
		if err != nil {
			return c, err
		}
		if err = json.Unmarshal(raw, to); err != nil {
			return c, err
		}
	}
	var db struct {
		Groups map[string]map[string]string
		Extras map[string]struct {
			Title, Flatpak, Winget string
			LinuxX64Only           bool
		}
	}
	if err := json.Unmarshal(catalog, &db); err != nil {
		return c, err
	}
	for _, g := range db.Groups {
		for k, name := range g {
			c.Titles[k] = name
		}
	}
	put := func(k, source, id string) {
		if c.Apps[k] == nil {
			c.Apps[k] = route{}
		}
		c.Apps[k][source] = id
	}
	r, err := readRecipes()
	if err != nil {
		return c, err
	}
	for k, id := range r.Windows {
		put(k, "winget", id)
	}
	for k, e := range db.Extras {
		c.Titles[k] = e.Title
		if !e.LinuxX64Only || t.arch == "amd64" {
			put(k, "flatpak", e.Flatpak)
		}
		put(k, "winget", e.Winget)
	}
	for k, arches := range c.Pins {
		for src := range arches[t.arch] {
			put(k, src, strings.TrimPrefix(k, "extra:"))
		}
	}
	if t.native == "apt" {
		put(ruKey, "vendor-deb", "rudesktop")
	}
	t.releaseRoutes(c)
	return c, nil
}
func nativeManager(release string, atomic bool) string {
	if atomic {
		return ""
	}
	values := map[string]string{}
	for _, line := range strings.Split(release, "\n") {
		k, v, _ := strings.Cut(line, "=")
		values[k] = strings.Trim(v, "\"' ")
	}
	for _, id := range strings.Fields(values["ID"] + " " + values["ID_LIKE"]) {
		switch id {
		case "debian", "ubuntu", "linuxmint":
			return "apt"
		case "arch", "manjaro", "endeavouros":
			return "pacman"
		case "opensuse", "opensuse-leap", "opensuse-tumbleweed", "suse", "opensuse-slowroll":
			return "zypper"
		}
	}
	return ""
}
func (t target) nativeSource() string {
	if t.fedora {
		return "rpm"
	}
	return t.native
}
func (t target) order() []string {
	if t.platform == "windows" {
		return []string{"winget", "exe", "msi", "scoop"}
	}
	switch t.nativeSource() {
	case "rpm":
		return []string{"rpm", "flatpak", "appimage"}
	case "apt":
		return []string{"apt", "deb", "flatpak", "appimage"}
	case "pacman":
		return []string{"pacman", "flatpak", "aur", "appimage"}
	case "zypper":
		return []string{"zypper", "flatpak", "appimage"}
	}
	return []string{"flatpak", "appimage"}
}
func (t target) choices(a route, pref sourcePrefs, key string) []string {
	var result []string
	for _, s := range t.appOrder(key) {
		if a[s] != "" {
			result = append(result, s)
		}
	}
	opt := pref.Apps[key]
	first := opt.First
	if first == "" {
		first = pref.First
	}
	if i := slices.Index(result, first); i > 0 {
		copy(result[1:i+1], result[:i])
		result[0] = first
	}
	if opt.Strict && len(result) > 0 {
		if opt.First != "" && result[0] != opt.First {
			return nil
		}
		result = result[:1]
	}
	return result
}
func (c sourceCatalog) options(t target) map[string][]string {
	options := map[string][]string{}
	for key, r := range c.Apps {
		if ids := t.choices(r, sourcePrefs{}, key); len(ids) > 0 {
			options[key] = ids
		}
	}
	return options
}
func (c sourceCatalog) keyFor(src, id string) string {
	for k, row := range c.Apps {
		if row[src] == id && id != "" {
			return k
		}
	}
	if src == "flatpak" {
		return "flathub:" + id
	}
	return src + ":" + id
}
func sourcePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "my-fedora", "sources.json")
}
func loadSources() (sourcePrefs, error) {
	var p sourcePrefs
	err := readJSON(sourcePath(), &p)
	if p.Apps == nil {
		p.Apps = map[string]choice{}
	}
	return p, err
}
func (p sourcePrefs) validate(c sourceCatalog) error {
	if p.First != "" && sourceNames[p.First] == "" {
		return fmt.Errorf("неизвестный источник")
	}
	for k, opt := range p.Apps {
		if c.Apps[k] == nil {
			kind, id, _ := strings.Cut(k, ":")
			if (kind != "flathub" && kind != "winget") || !packageID.MatchString(id) || len(id) > 200 || opt.First != "" {
				return fmt.Errorf("неизвестная программа")
			}
		} else if opt.First != "" && c.Apps[k][opt.First] == "" {
			return fmt.Errorf("источник недоступен для %s", c.Titles[k])
		}
	}
	return nil
}
func (t target) linuxArch() string {
	return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[t.arch]
}

// A single transaction previews one set of exact IDs. Only a confirmed
// absence permits trying a lower priority. All other failures are surfaced.
type resolver struct {
	releases  releaseCache
	t         target
	c         sourceCatalog
	pref      sourcePrefs
	installed map[string]map[string]string
	available map[string]map[string]bool
	errors    map[string]error
	wanted    map[string][]string
}

func newResolver(t target, c sourceCatalog, pref sourcePrefs, names map[string]string) *resolver {
	r := &resolver{releases: releaseCache{}, t: t, c: c, pref: pref, installed: map[string]map[string]string{}, available: map[string]map[string]bool{}, errors: map[string]error{}, wanted: map[string][]string{}}
	for key := range names {
		for _, src := range t.choices(c.Apps[key], pref, key) {
			r.wanted[src] = append(r.wanted[src], c.Apps[key][src])
		}
	}
	for _, ids := range r.wanted {
		slices.Sort(ids)
	}
	return r
}
func appImageID(key string, row route) string {
	if row["appimage"] != "" {
		return row["appimage"]
	}
	if strings.HasPrefix(key, "extra:") {
		return strings.TrimPrefix(key, "extra:")
	}
	return row["rpm"]
}

// Cache an inventory failure as well as a successful read, and only consult
// managers that can contain the application currently being reviewed.
func (r *resolver) inventory(src string) (map[string]string, error) {
	if src == "zypper" {
		src = "rpm"
	}
	if _, ok := r.installed[src]; !ok {
		r.installed[src], r.errors["installed:"+src] = r.t.inventory(src, r.c)
	}
	return r.installed[src], r.errors["installed:"+src]
}
func (r *resolver) existing(key string) (string, error) {
	order := r.t.appOrder(key)
	if key == discordKey && r.t.platform == "linux" {
		if r.t.discordLocal() {
			return "Discord Stable · ~/.local/opt/Discord", nil
		}
		if r.t.has("discord") {
			return "Discord · локальная копия", nil
		}
	}
	if key == piKey && r.t.home != "" {
		if _, e := os.Stat(filepath.Join(r.t.home, ".local/opt/pi-desktop/PI-Desktop.AppImage")); e == nil {
			return "PI Desktop · локальный AppImage", nil
		}
	}

	if r.t.platform == "linux" && releaseRepos[key] != "" && key != compassKey {
		if r.t.has("rpm") {
			order = append(order, "ghrpm")
		}
		if r.t.has("dpkg-query") {
			order = append(order, "ghdeb")
		}
	}
	if r.t.platform == "linux" && r.t.nativeSource() == "" {
		order = append(order, "rpm")
	}
	var failed error
	for _, src := range order {
		id := r.c.Apps[key][src]
		if key == compassKey && src == "canary" {
			src = "flatpak"
		}
		if src == "ghrpm" {
			src = "rpm"
		}
		if src == "ghdeb" {
			src = "apt"
		}
		if src == "appimage" && r.t.home != "" {
			id = appImageID(key, r.c.Apps[key])
		}
		if id == "" {
			continue
		}
		installed, err := r.inventory(src)
		if err != nil {
			// A definite match in another format is still safe to report.
			if failed == nil {
				failed = fmt.Errorf("Нельзя исключить дубликат — %w", err)
			}
			continue
		}
		if installed[id] != "" {
			return sourceNames[src] + " · " + id, nil
		}
	}
	return "", failed
}
func (r *resolver) resolve(key string) (string, string, error) {
	var reasons []string
	for _, src := range r.t.choices(r.c.Apps[key], r.pref, key) {
		id := r.c.Apps[key][src]
		ok, err := r.probe(key, src, id)
		if err != nil {
			return "", "", fmt.Errorf("%s · %w", sourceNames[src], err)
		}
		if ok {
			detail := sourceNames[src] + " · " + id
			if pin := r.c.Pins[key][r.t.arch][src]; pin.URL != "" {
				detail += " · " + pin.Version + " · GitHub Releases · SHA256"
			}
			if key == dshKey {
				detail += " · сборка сообщества без подписи · " + releaseRepos[key]
			}
			if src == "ghrpm" || src == "ghdeb" {
				detail += " · Polkit"
			}
			if src == "discord" {
				detail = "Discord Stable · " + r.c.Pins[key][r.t.arch][src].Version + " · официальный обновлятор · SHA256 · ~/.local/opt/Discord"
			}
			if src == "aur" {
				detail += " · проверьте PKGBUILD и подтвердите сборку в терминале"
			}
			if src == r.t.nativeSource() || src == "deb" {
				detail += " · Polkit"
			}
			if len(reasons) > 0 {
				detail += "\nПропущено — " + strings.Join(reasons, "\n")
			}
			return src, detail, nil
		}
		reason := "пакет не найден"
		switch src {
		case "rpm", "apt", "pacman", "zypper", "deb":
			if !r.t.has("pkexec") {
				reason = "нет Polkit"
			} else if src == "deb" {
				reason = "сборка недоступна"
			}
		case "winget", "flatpak":
			if !r.t.has(src) {
				reason = "менеджер не установлен"
			}
		case "aur":
			if helper, _ := r.t.aurTools(); helper == "" {
				reason = "нужны paru или yay и терминал"
			}
		case "scoop":
			reason = "нет Scoop, каталога или пакета"
		case "appimage", "exe", "msi":
			reason = "сборка недоступна"
		}
		reasons = append(reasons, sourceNames[src]+" ("+id+") — "+reason)
	}
	if len(reasons) == 0 {
		return "", "", fmt.Errorf("нет подходящего источника для системы и архитектуры")
	}
	return "", "", fmt.Errorf("Нет доступного источника.\n%s", strings.Join(reasons, "\n"))
}
