package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Receipts are only hints. Never use a package ID, path or URL read from
// disk to run a command. Reconstruct the action from the current catalog.
type receipt struct{ Source, Installed, Version, SHA256 string }

func receiptPath() string { return filepath.Join(filepath.Dir(sourcePath()), "downloads.json") }

// DEB build metadata is checked against the exact package after installation.
// Windows installers sometimes add a fourth, zero-valued version component.
func directVersionMatches(src, got, want string) bool {
	if got == "" || want == "" {
		return false
	}
	switch src {
	case "deb":
		v, _, _ := strings.Cut(normalizedVersion(got), "+")
		return v == want
	case "exe", "msi":
		return got == want || got == want+".0"
	}
	return false
}
func saveReceipt(key, src, installed string, pin artifact) error {
	m := map[string]receipt{}
	if err := readJSON(receiptPath(), &m); err != nil {
		return err
	}
	if m == nil {
		m = map[string]receipt{}
	}
	m[key] = receipt{src, installed, pin.Version, pin.SHA256}
	return writeJSON(receiptPath(), m)
}
func newerPin(next, old string) bool {
	a, b := strings.Split(next, "."), strings.Split(old, ".")
	if len(a) != len(b) {
		return false
	}
	for i, s := range a {
		x, e := strconv.ParseUint(s, 10, 32)
		y, f := strconv.ParseUint(b[i], 10, 32)
		if e != nil || f != nil {
			return false
		}
		if x != y {
			return x > y
		}
	}
	return false
}
func (t target) directUpdates(c sourceCatalog, skip map[string]bool) ([]component, error) {
	var records map[string]receipt
	if err := readJSON(receiptPath(), &records); err != nil {
		return nil, err
	}
	var result []component
	for k, rec := range records {
		key, src := k, rec.Source
		pin := c.Pins[key][t.arch][src]
		if pin.URL == "" || src != "appimage" && src != "deb" && src != "msi" && src != "exe" {
			continue
		}
		check := src
		if check == "deb" {
			check = "apt"
		}
		id := c.Apps[key][src]
		inv, err := t.inventory(check, c)
		if err != nil {
			return nil, err
		}
		if inv[id] == "" || inv[id] != rec.Installed {
			continue
		}
		if src != "appimage" {
			skip[key] = true
		}
		if !newerPin(pin.Version, rec.Version) {
			continue
		}
		if src == "appimage" {
			path := filepath.Join(t.home, "Applications", id+".AppImage")
			hash, err := fileDigest(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if hash != rec.SHA256 {
				return nil, fmt.Errorf("файл %s изменён вручную", path)
			}
		}
		result = append(result, component{Title: c.Titles[key], Key: src + ":" + key, Source: sourceNames[src] + " · SHA256", Current: rec.Version, Next: pin.Version, manager: "direct", id: id, custom: func() error {
			if _, err := directInstall(t, c, key, src, true); err != nil {
				return err
			}
			live, err := t.inventory(check, c)
			if err != nil {
				return err
			}
			if live[id] == "" || src != "appimage" && (live[id] == rec.Installed || !directVersionMatches(src, live[id], pin.Version)) {
				return fmt.Errorf("новая версия не подтверждена")
			}
			if src == "appimage" {
				return nil
			}
			return saveReceipt(key, src, live[id], pin)
		}})
	}
	return result, nil
}

func (t target) managerUpdates(c sourceCatalog, src string, skip map[string]bool) ([]component, error) {
	inv, err := t.inventory(src, c)
	if err != nil {
		return nil, err
	}
	next := map[string]string{}
	switch src {
	case "apt":
		out, err := t.run("apt", "list", "--upgradable")
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) >= 3 {
				if id, _, ok := strings.Cut(f[0], "/"); ok {
					next[id] = f[1]
				}
			}
		}
	case "zypper":
		out, err := t.run("zypper", "--xmlout", "--non-interactive", "--no-refresh", "list-updates")
		if err != nil && exitCode(err) != 100 {
			return nil, err
		}
		var data zyppOutput
		if err := xml.Unmarshal([]byte(out), &data); err != nil {
			return nil, err
		}
		for _, item := range data.Updates {
			next[item.Name] = item.Version
		}
	case "pacman", "aur":
		cmd, args := "pacman", []string{"-Qu"}
		if src == "aur" {
			cmd, _ = t.aurTools()
			if cmd == "" {
				return nil, nil
			}
			args = []string{"-Qua"}
		}
		out, err := t.run(cmd, args...)
		if err != nil && exitCode(err) != 1 {
			return nil, err
		}
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) >= 4 && f[2] == "->" {
				next[f[0]] = f[3]
			}
		}
	case "scoop":
		out, err := scoop(t.run, "status", "")
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 3 {
				next[f[0]] = f[2]
			}
		}
	}
	var result []component
	for key, row := range c.Apps {
		id := row[src]
		if id == "" || inv[id] == "" || skip[key] {
			continue
		}
		lookup := id
		if src == "scoop" {
			lookup = filepath.Base(id)
			skip[key] = true
		}
		if next[lookup] == "" || next[lookup] == inv[id] {
			continue
		}
		item := component{Title: c.Titles[key], Key: src + ":" + id, Source: sourceNames[src], Current: inv[id], Next: next[lookup], manager: src, id: id}
		if src == "aur" {
			item.custom = func() error {
				if err := t.buildAUR(id); err != nil {
					return err
				}
				live, err := t.inventory(src, c)
				if err != nil {
					return err
				}
				if live[id] != next[lookup] {
					return fmt.Errorf("проверьте результат сборки AUR")
				}
				return nil
			}
		}
		result = append(result, item)
	}
	return result, nil
}

func (t target) additionalScans(report *updateReport, add func(string, []component, error)) {
	c, err := sourcesFor(t)
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		report.Items = nil
		return
	}
	pref, err := loadSources()
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		for i := range report.Items {
			report.Items[i].Auto = false
		}
	}
	if err == nil {
		t.scanReleases(c, pref, add)
		if t.home != "" && t.platform == "linux" && (t.native == "apt" || t.fedora) {
			items, e := t.ruUpdate()
			if e != nil || len(items) > 0 {
				add("RuDesktop", items, e)
			}
		}
	}
	skip := map[string]bool{}
	if t.home != "" {
		direct, e := t.directUpdates(c, skip)
		if len(direct) > 0 || e != nil {
			add("Прямые загрузки", direct, e)
		}
		if e != nil {
			for i := range report.Items {
				if report.Items[i].manager == "winget" {
					report.Items[i].Auto = false
				}
			}
		}
	}
	if t.platform == "windows" && (t.has("scoop") || t.has("scoop.cmd")) {
		items, e := t.managerUpdates(c, "scoop", skip)
		add("Scoop", items, e)
		if e != nil {
			for i := range report.Items {
				if report.Items[i].manager == "winget" {
					report.Items[i].Auto = false
				}
			}
		}
	}
	for _, src := range []string{"apt", "pacman", "zypper", "aur"} {
		if t.native == src || src == "aur" && t.native == "pacman" {
			items, e := t.managerUpdates(c, src, skip)
			add(sourceNames[src], items, e)
		}
	}
	filtered := report.Items[:0]
	for _, item := range report.Items {
		id, _, _ := strings.Cut(item.id, "/")
		key := c.keyFor(item.manager, id)
		if item.manager == "winget" && skip[key] {
			continue
		}
		if pref.Apps[key].ManualUpdates {
			item.Auto = false
		}
		filtered = append(filtered, item)
	}
	report.Items = filtered
}
