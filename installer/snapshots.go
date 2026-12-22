package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Snapshots contain typed preferences, never entire profiles, paths or executable files.
type profileSettings struct {
	Flags    map[string]bool   `json:"flags,omitempty"`
	Numbers  map[string]int    `json:"numbers,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Versions map[string]string `json:"versions,omitempty"`
	Plugins  map[string]bool   `json:"plugins,omitempty"`
}
type snapshot struct {
	Profile string          `json:"profile"`
	Created time.Time       `json:"created"`
	Data    profileSettings `json:"data"`
}
type snapshotInfo struct {
	ID      string `json:"id"`
	Profile string `json:"profile"`
	Date    string `json:"date"`
	Fields  string `json:"fields"`
}
type profileFile struct {
	path, key, profile string
	fields             map[string]bool // true for a boolean, false for a bounded integer
}

func (t target) profileFor(key, flat string) profileFile {
	p := profileFile{key: key, profile: key}
	if !filepath.IsAbs(t.home) {
		return profileFile{}
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(t.home, ".config")
	}
	if t.platform == "windows" {
		config = os.Getenv("APPDATA")
	}
	if flat != "" {
		if !packageID.MatchString(flat) {
			return profileFile{}
		}
		config = filepath.Join(t.home, ".var/app", flat, "config")
		p.profile += ":flatpak"
	}
	switch key {
	case piKey:
		p.path = filepath.Join(t.home, ".pi-desktop/plugins/registry.json")
	case dshKey:
		root := os.Getenv("DSH_HOME")
		if root == "" {
			root = filepath.Join(t.home, ".dsh")
		}
		p.path = filepath.Join(root, "profiles/desktop/package.json")
	case "rpm:code":
		p.path = filepath.Join(config, "Code/User/settings.json")
		p.fields = map[string]bool{"editor.fontSize": false, "editor.tabSize": false, "editor.minimap.enabled": true, "editor.wordBasedSuggestionsOnlySameLanguage": true, "editor.insertSpaces": true, "files.trimTrailingWhitespace": true, "files.insertFinalNewline": true, "workbench.activityBar.visible": true}
	case discordKey:
		p.path = filepath.Join(config, "discord/settings.json")
		if flat == "" && t.platform == "linux" {
			p.path = filepath.Join(t.discordRoot(), "settings.json")
		}
		p.fields = map[string]bool{"IS_MAXIMIZED": true, "IS_MINIMIZED": true, "OPEN_ON_STARTUP": true, "MINIMIZE_TO_TRAY": true, "USE_HW_ACCELERATION": true}
	default:
		return profileFile{}
	}
	if !filepath.IsAbs(p.path) {
		return profileFile{}
	}
	return p
}

func (p profileFile) read() ([]byte, error) {
	if p.path == "" {
		return nil, nil
	}
	st, err := os.Lstat(p.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil, fmt.Errorf("неподдерживаемый файл профиля %s", p.path)
	}
	return os.ReadFile(p.path)
}

func (v profileSettings) summary() string {
	var fields []string
	for k := range v.Flags {
		fields = append(fields, k)
	}
	for k := range v.Numbers {
		fields = append(fields, k)
	}
	for k := range v.Options {
		fields = append(fields, k)
	}
	for k, on := range v.Plugins {
		label := k
		if version := v.Versions[k]; version != "" {
			label += " " + version
		}
		if on {
			label += " (вкл.)"
		} else {
			label += " (выкл.)"
		}
		fields = append(fields, label)
	}
	slices.Sort(fields)
	return strings.Join(fields, ", ")
}

// Only existing, known plugins are switched. Do not edit dependencies,
// grant permissions, or restore entries which have since been uninstalled.
func (p profileFile) edit(raw []byte, restore *profileSettings) (profileSettings, []byte, error) {
	current := profileSettings{Flags: map[string]bool{}, Numbers: map[string]int{}, Plugins: map[string]bool{}, Options: map[string]string{}, Versions: map[string]string{}}
	if raw == nil {
		return current, nil, nil
	}
	fail := func() (profileSettings, []byte, error) {
		return current, nil, fmt.Errorf("не удалось разобрать настройки %s", p.path)
	}
	var doc any
	if p.key == piKey || p.key == dshKey {
		var catalogData favoriteCatalog
		if json.Unmarshal(catalog, &catalogData) != nil {
			return fail()
		}
		known := catalogData.Presets[p.key]
		if p.key == piKey {
			var rows []map[string]json.RawMessage
			if json.Unmarshal(raw, &rows) != nil || rows == nil {
				return fail()
			}
			for _, row := range rows {
				var id string
				var on bool
				if json.Unmarshal(row["id"], &id) != nil || known[id] == "" || json.Unmarshal(row["enabled"], &on) != nil {
					continue
				}
				current.Plugins[id] = on
				var version string
				if json.Unmarshal(row["version"], &version) == nil && versionPattern.MatchString(version) {
					current.Versions[id] = version
				}
				if restore != nil {
					if value, ok := restore.Plugins[id]; ok {
						row["enabled"], _ = json.Marshal(value)
					}
				}
			}
			doc = rows
		} else {
			var root, dsh, profile map[string]json.RawMessage
			var deps map[string]string
			var bundles []string
			if json.Unmarshal(raw, &root) != nil || json.Unmarshal(root["dsh"], &dsh) != nil || json.Unmarshal(dsh["profile"], &profile) != nil || json.Unmarshal(profile["bundles"], &bundles) != nil || bundles == nil {
				return fail()
			}
			if root["dependencies"] != nil && json.Unmarshal(root["dependencies"], &deps) != nil {
				return fail()
			}
			var added []string
			for id := range known {
				if deps[id] == "" {
					continue
				}
				if version := deps[id]; versionPattern.MatchString(version) {
					current.Versions[id] = version
				}
				on := slices.Contains(bundles, id)
				current.Plugins[id] = on
				if restore != nil {
					if value, ok := restore.Plugins[id]; ok && value != on {
						if value {
							added = append(added, id)
						} else {
							bundles = slices.DeleteFunc(bundles, func(v string) bool { return v == id })
						}
					}
				}
			}
			slices.Sort(added)
			profile["bundles"], _ = json.Marshal(append(bundles, added...))
			dsh["profile"], _ = json.Marshal(profile)
			root["dsh"], _ = json.Marshal(dsh)
			doc = root
		}
	} else {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj == nil {
			return fail()
		}
		if p.key == "rpm:code" {
			allowed := map[string][]string{
				"claudeCode.preferredLocation": {"panel", "sidebar", "terminal", "editor", "auxiliaryBar"},
				"editor.wordWrap":              {"on", "off", "wordWrapColumn", "bounded"},
				"workbench.sideBar.location":   {"left", "right"},
			}
			for key, options := range allowed {
				var value string
				if json.Unmarshal(obj[key], &value) == nil && slices.Contains(options, value) {
					current.Options[key] = value
				}
				if restore != nil && slices.Contains(options, restore.Options[key]) {
					obj[key], _ = json.Marshal(restore.Options[key])
				}
			}
		}
		for k, flag := range p.fields {
			if flag {
				var b bool
				if json.Unmarshal(obj[k], &b) == nil && string(obj[k]) != "null" {
					current.Flags[k] = b
				}
				if restore != nil {
					if v, ok := restore.Flags[k]; ok {
						obj[k], _ = json.Marshal(v)
					}
				}
			} else {
				var n int
				if json.Unmarshal(obj[k], &n) == nil && n > 0 && n <= 200 {
					current.Numbers[k] = n
				}
				if restore != nil {
					if v, ok := restore.Numbers[k]; ok && v > 0 && v <= 200 {
						obj[k], _ = json.Marshal(v)
					}
				}
			}
		}
		doc = obj
	}
	if restore == nil {
		return current, nil, nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	return current, out, err
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func backupDir() string {
	path := sourcePath()
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Join(filepath.Dir(path), "backups")
}
func saveSnapshot(profile string, v profileSettings) (string, error) {
	if v.summary() == "" {
		return "", nil
	}
	dir := backupDir()
	if dir == "" {
		return "", fmt.Errorf("нет каталога резервных копий")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("неверный каталог резервных копий")
	}
	data, err := json.Marshal(snapshot{profile, time.Now().UTC(), v})
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, digest(data)+".json")
	if err := writeAtomic(path, data, 0600); err != nil {
		return "", err
	}
	return path, nil
}

var backupID = regexp.MustCompile("^[0-9a-f]{64}$")

func readSnapshot(id string) (snapshot, error) {
	var s snapshot
	if backupDir() != "" && backupID.MatchString(id) {
		file := filepath.Join(backupDir(), id+".json")
		if st, e := os.Lstat(file); e == nil && st.Mode().IsRegular() && st.Size() < 1<<20 {
			if raw, e := os.ReadFile(file); e == nil && digest(raw) == id && json.Unmarshal(raw, &s) == nil && s.Data.summary() != "" {
				return s, nil
			}
		}
	}
	return snapshot{}, fmt.Errorf("резервная копия отсутствует или повреждена")
}
func snapshots() []snapshotInfo {
	var list []snapshotInfo
	if backupDir() == "" {
		return nil
	}
	files, _ := os.ReadDir(backupDir())
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok {
			continue
		}
		s, e := readSnapshot(id)
		if e == nil {
			list = append(list, snapshotInfo{id, s.Profile, s.Created.Format(time.RFC3339Nano), s.Data.summary()})
		}
	}
	slices.SortFunc(list, func(a, b snapshotInfo) int { return strings.Compare(b.Date, a.Date) })
	return list
}
func (p profileFile) capture() (profileSettings, []byte, error) {
	raw, err := p.read()
	if err != nil {
		return profileSettings{}, nil, err
	}
	v, _, err := p.edit(raw, nil)
	return v, raw, err
}
func (p profileFile) restore(id string, expected []byte) error {
	s, err := readSnapshot(id)
	if err != nil {
		return err
	}
	if p.path == "" || p.profile != s.Profile {
		return fmt.Errorf("копия другого профиля")
	}
	raw, err := p.read()
	if err != nil {
		return err
	}
	if raw == nil || digest(raw) != digest(expected) {
		return fmt.Errorf("профиль изменился или отсутствует, повторите проверку")
	}
	before, out, err := p.edit(raw, &s.Data)
	if err != nil {
		return err
	}
	after, _, err := p.edit(out, nil)
	if err != nil {
		return err
	}
	for k, v := range s.Data.Options {
		if current, ok := after.Options[k]; !ok || current != v {
			return fmt.Errorf("недопустимый параметр %s", k)
		}
	}
	for id, on := range s.Data.Plugins {
		if v := s.Data.Versions[id]; v != "" && after.Versions[id] != v {
			return fmt.Errorf("версия плагина %s изменилась, ожидалась %s", id, v)
		}
		if v, ok := after.Plugins[id]; !ok || v != on {
			return fmt.Errorf("сначала установите совместимый плагин %s", id)
		}
	}
	for k, n := range s.Data.Numbers {
		if v, ok := after.Numbers[k]; !ok || v != n {
			return fmt.Errorf("недопустимый параметр %s", k)
		}
	}
	for k, b := range s.Data.Flags {
		if v, ok := after.Flags[k]; !ok || v != b {
			return fmt.Errorf("недопустимый параметр %s", k)
		}
	}
	if _, err = saveSnapshot(p.profile, before); err != nil {
		return err
	}
	if err = writeAtomic(p.path, out, 0600); err != nil {
		return err
	}
	check, err := p.read()
	if err != nil || digest(check) != digest(out) {
		return fmt.Errorf("восстановление не подтверждено")
	}
	return nil
}

// Called for both scheduled and explicitly selected updates, before any
// command for that profile. A failed backup only blocks the affected items.
func (t target) backupBeforeUpdate() func(component) error {
	c, err := sourcesFor(t)
	saved := map[string]bool{}
	return func(item component) error {
		if err != nil {
			return err
		}
		key, flat := "", ""
		switch item.manager {
		case "flatpak":
			flat, _, _ = strings.Cut(item.id, "/")
			key = c.keyFor("flatpak", flat)
		case "direct":
			if item.Key == "discord:stable" {
				key = discordKey
			} else if item.id == "deepseek-harness" || item.id == "pi-desktop" {
				key = "rpm:" + item.id
			}
		default:
			key = c.keyFor(item.manager, item.id)
		}
		p := t.profileFor(key, flat)
		if p.path == "" || saved[p.profile] {
			return nil
		}
		prefs, _, e := p.capture()
		if e != nil {
			return e
		}
		if _, e = saveSnapshot(p.profile, prefs); e != nil {
			return e
		}
		saved[p.profile] = true
		return nil
	}
}
