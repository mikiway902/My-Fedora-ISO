package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type component struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	Current string `json:"current"`
	Next    string `json:"next"`
	Auto    bool   `json:"auto"`
	Build   string `json:"build,omitempty"`
	// The native package manager is the only source of executable arguments.
	manager, scope, id string
	silentRetry        bool
	custom             func() error
}

type updateReport struct {
	events     []historyEntry
	Deferred   []string    `json:"deferred,omitempty"`
	Reboot     bool        `json:"reboot,omitempty"`
	Checked    int64       `json:"checked"`
	Generation string      `json:"generation"`
	Items      []component `json:"items"`
	Sources    []string    `json:"sources"`
	Errors     []string    `json:"errors"`
	Applied    []string    `json:"applied"`
}

type updateRequest struct {
	Generation string   `json:"generation"`
	Keys       []string `json:"keys"`
}

func installedFlathub(run runner, scope string) (map[string]component, error) {
	out, err := run("flatpak", "list", scope, "--app", "--columns=application,arch,branch,origin,version,name,active")
	if err != nil {
		return nil, err
	}
	installed := map[string]component{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 5 || !packageID.MatchString(f[0]) || len(f[0]) > 200 || f[2] != "stable" || f[3] != "flathub" || !slices.Contains([]string{"x86_64", "aarch64", "i386", "arm"}, f[1]) {
			continue
		}
		id := strings.Join(f[:3], "/")
		name := f[0]
		if len(f) >= 6 && f[5] != "" {
			name = f[5]
		}
		source := "Flathub · система"
		if scope == "--user" {
			source = "Flathub · пользователь"
		}
		build := ""
		if len(f) > 6 {
			build = f[6]
		}
		installed[id] = component{Build: build, Key: "flatpak:" + scope + ":" + id, Source: source, Title: name, Current: f[4], Auto: scope == "--user", manager: "flatpak", scope: scope, id: id}
	}
	return installed, nil
}

func flatpakUpdates(run runner, scope string) ([]component, error) {
	ok, err := flathubRemote(run, scope)
	if err != nil || !ok {
		return nil, err
	}
	installed, err := installedFlathub(run, scope)
	if err != nil || len(installed) == 0 {
		return nil, err
	}
	out, err := run("flatpak", "remote-ls", scope, "--app", "--updates", "--columns=application,arch,branch,version,name,commit", "flathub")
	if err != nil {
		return nil, err
	}
	var result []component
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		id := strings.Join(f[:3], "/")
		if app, ok := installed[id]; ok {
			if len(f) > 3 {
				app.Next = f[3]
			}
			active := app.Build
			app.Build = ""
			if len(f) > 5 && f[5] != "-" {
				app.Build = f[5]
			}
			if app.Build != "" && app.Build == active {
				continue
			}
			result = append(result, app)
			delete(installed, id)
		}
	}
	return result, nil
}

func rpmUpdates(run runner) ([]component, error) {
	c, err := sourcesFor(target{})
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for key, row := range c.Apps {
		if row["rpm"] != "" {
			names[row["rpm"]] = c.Titles[key]
		}
	}
	versions, err := rpmVersions(run)
	if err != nil {
		return nil, err
	}
	for id := range versions {
		if names[id] == "" {
			delete(versions, id)
		}
	}
	if len(versions) == 0 {
		return nil, nil
	}
	// DNF5 5.4.6 on the Fedora 45 release image prints a literal backslash-t.
	// Pass actual delimiters, which also work with newer DNF5 releases.
	out, err := run("dnf5", "-q", "repoquery", "--upgrades", "--latest-limit=1", "--queryformat", "%{name}\t%{evr}\n")
	if err != nil {
		return nil, err
	}
	var result []component
	for _, line := range strings.Split(out, "\n") {
		id, v, ok := strings.Cut(line, "\t")
		if strings.TrimSpace(line) != "" && (!ok || id == "" || v == "" || strings.Contains(v, "\t")) {
			return nil, fmt.Errorf("не удалось разобрать список обновлений DNF5")
		}
		if ok && versions[id] != "" {
			result = append(result, component{Key: "rpm:" + id, Title: names[id], Current: versions[id], Next: v, Source: "Fedora · RPM", manager: "rpm", id: id})
			delete(versions, id)
		}
	}
	return result, nil
}

// Parse only complete rows from a single WinGet source, ignoring localized
// headers, truncation, progress indicators and ambiguous version columns.
func wingetUpdates(run runner, scope string) ([]component, error) {
	out, err := run("winget", "list", "--upgrade-available", "--scope", scope, "--source", "winget", "--disable-interactivity")
	if err != nil {
		if strings.Contains(err.Error(), "0x8a150014") || strings.Contains(err.Error(), "0x8a15002b") {
			return nil, nil
		}
		return nil, err
	}
	seen := map[string]bool{}
	started := false
	var result []component
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !started {
			started = len(line) > 6 && strings.Trim(line, "-") == ""
			continue
		}
		f := strings.Fields(line)
		if len(f) >= 5 && f[len(f)-1] == "winget" {
			f = f[:len(f)-1]
		}
		n := len(f)
		if n < 4 {
			continue
		}
		id := f[n-3]
		if len(id) > 200 || !packageID.MatchString(id) || seen[id] || strings.ContainsAny(f[n-1]+f[n-2], "…<>") {
			continue
		}
		seen[id] = true
		source := "WinGet · система"
		if scope == "user" {
			source = "WinGet · пользователь"
		}
		result = append(result, component{Key: "winget:" + scope + ":" + id, Title: strings.Join(f[:n-3], " "), Source: source, Current: f[n-2], Next: f[n-1], Auto: scope == "user", manager: "winget", scope: scope, id: id})
	}
	return result, nil
}

func (t target) scan() updateReport {
	report := updateReport{Checked: time.Now().Unix()}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		report.Errors = []string{err.Error()}
		return report
	}
	report.Generation = hex.EncodeToString(token[:])
	add := func(source string, items []component, err error) {
		if err != nil {
			report.Errors = append(report.Errors, source+" · "+err.Error())
			return
		}
		report.Sources = append(report.Sources, source)
		report.Items = append(report.Items, items...)
	}
	if t.platform == "windows" && t.has("winget") {
		for _, scope := range []string{"user", "machine"} {
			items, err := wingetUpdates(t.run, scope)
			add("WinGet "+scope, items, err)
		}
	}
	if t.platform == "linux" && t.has("flatpak") {
		for _, scope := range []string{"--user", "--system"} {
			items, err := flatpakUpdates(t.run, scope)
			add("Flathub "+scope, items, err)
		}
	}
	if t.fedora {
		items, err := rpmUpdates(t.run)
		add("DNF5", items, err)
	}
	t.additionalScans(&report, add)
	if len(report.Sources) == 0 && len(report.Errors) == 0 {
		report.Errors = append(report.Errors, "Нет доступного менеджера пакетов для проверки")
	}
	return report
}

func (r updateReport) selection(req updateRequest) (map[string]component, error) {
	if req.Generation == "" || req.Generation != r.Generation || len(req.Keys) == 0 {
		return nil, fmt.Errorf("повторите проверку обновлений")
	}
	selected := map[string]component{}
	for _, item := range r.Items {
		if slices.Contains(req.Keys, item.Key) {
			selected[item.Key] = item
		}
	}
	if len(selected) != len(req.Keys) {
		return nil, fmt.Errorf("список обновлений изменился")
	}
	return selected, nil
}

// Manual requests are compared with a fresh scan. No package name from the UI
// or the persisted settings is passed directly to a command.
func (r *updateReport) apply(run runner, selected map[string]component, automatic bool) {
	r.applyChecked(run, selected, automatic, nil)
}

func (r *updateReport) applyChecked(run runner, selected map[string]component, automatic bool, before func(component) error) {
	var rpms []string
	var pending []component
	var remaining []component
	if !automatic {
		for key, old := range selected {
			if !slices.ContainsFunc(r.Items, func(item component) bool { return item.Key == key }) {
				r.Errors = append(r.Errors, old.Title+" · предложение изменилось или уже установлено, повторите проверку")
			}
		}
	}
	for _, item := range r.Items {
		old, ok := selected[item.Key]
		if (automatic && !item.Auto) || (!automatic && (!ok || old.Next != item.Next || old.Current != item.Current || old.Build != item.Build)) {
			remaining = append(remaining, item)
			if ok {
				r.Errors = append(r.Errors, item.Title+" · версия изменилась, проверьте ещё раз")
			}
			continue
		}
		if before != nil {
			if err := before(item); err != nil {
				remaining = append(remaining, item)
				r.outcome(item, err)
				if errors.Is(err, errAppRunning) {
					r.Deferred = append(r.Deferred, item.Title)
				} else {
					r.Errors = append(r.Errors, item.Title+" · не удалось сохранить настройки · "+err.Error())
				}
				continue
			}
		}
		var err error
		switch item.manager {
		case "flatpak":
			_, err = run("flatpak", "update", item.scope, "--noninteractive", "app/"+item.id)
		case "winget":
			args := []string{"upgrade", "--id", item.id, "--exact", "--source", "winget", "--scope", item.scope, "--version", item.Next, "--disable-interactivity"}
			if automatic || item.silentRetry {
				args = append(args, "--silent")
			}
			_, err = run("winget", args...)
		case "apt", "pacman", "zypper":
			_, err = nativeInstall(run, item.manager, item.id, true)
		case "scoop":
			_, err = scoop(run, "update", item.id)
		case "direct", "aur":
			err = item.custom()
		case "rpm":
			rpms = append(rpms, item.id)
		default:
			err = fmt.Errorf("неизвестный источник")
		}
		if err != nil {
			r.outcome(item, err)
			r.Errors = append(r.Errors, item.Title+" · "+err.Error())
			remaining = append(remaining, item)
		} else if item.manager == "direct" || item.manager == "aur" {
			// These handlers verify their own artifacts and versions.
			r.outcome(item, nil)
			r.Applied = append(r.Applied, item.Title)
		} else {
			pending = append(pending, item)
		}
	}
	var rpmErr error
	if len(rpms) > 0 {
		args := append([]string{"/usr/bin/dnf5", "-y", "upgrade"}, rpms...)
		_, rpmErr = run("/usr/bin/pkexec", args...)
	}
	// Reuse inventory reads within a scope. WinGet queries each exact ID.
	// A successful group transaction may have skipped some RPMs.
	checks := map[string]versionCheck{}
	for _, item := range pending {
		group := item.manager + ":" + item.scope
		check := checks[group]
		if check == nil {
			check = readBack(run, item.manager, item.scope)
			checks[group] = check
		}
		err := check(item)
		if item.manager == "rpm" && rpmErr != nil {
			err = rpmErr
		}
		if err != nil {
			remaining = append(remaining, item)
			r.outcome(item, err)
			r.Errors = append(r.Errors, item.Title+" · "+err.Error())
			continue
		}
		r.outcome(item, nil)
		r.Applied = append(r.Applied, item.Title)
	}
	r.Items = remaining
}

// Caller holds desktop.mu. A single worker owns both scan and application,
// serialized with the existing favorites and store installers.
func (s *session) beginUpdates(apply bool, req updateRequest, automatic bool) error {
	return s.startUpdates(apply, req, automatic, false)
}
func (s *session) startUpdates(apply bool, req updateRequest, automatic, retryWaiting bool) error {
	d := s.desktop
	var selected map[string]component
	var err error
	retries := map[string]queuedUpdate{}
	if retryWaiting {
		selected = map[string]component{}
		for _, key := range req.Keys {
			retry, ok := d.waiting[key]
			if !ok {
				return fmt.Errorf("отложенный выбор изменился")
			}
			retries[key] = retry
			selected[key] = retry.Item
		}
	} else if apply && !automatic {
		selected, err = d.result.selection(req)
		if err != nil {
			return err
		}
	}
	if !s.busy.TryLock() {
		return fmt.Errorf("другая операция ещё выполняется")
	}
	for key := range selected {
		delete(d.waiting, key)
	}
	d.running = "Проверяем обновления…"
	if apply {
		d.running = "Проверяем и устанавливаем обновления…"
	}
	s.installing.Store(true)
	go func() {
		defer s.busy.Unlock()
		defer s.installing.Store(false)
		t := host(s.run)
		report := t.scan()
		if apply {
			s.applyUpdates(t, &report, selected, automatic, retries)
		}
		report.Reboot = t.rebootRequired()
		d.mu.Lock()
		defer d.mu.Unlock()
		outcome := "Готово"
		if len(report.Errors) > 0 {
			outcome = "Ошибка"
		}
		report.events = append(report.events, historyEntry{Action: "Проверка", Title: "Обновления", Source: "My Fedora", Outcome: outcome})
		d.record(report.events...)
		d.notifyReport(report)
		d.result = report
		d.running = ""
		if err := writeJSON(filepath.Join(d.dir, "last-check.json"), report); err != nil {
			d.result.Errors = append(d.result.Errors, err.Error())
		}
	}()
	return nil
}

func (d *desktop) due(now time.Time) bool {
	if !d.installed || !d.prefs.Check || d.running != "" {
		return false
	}
	elapsed := now.Sub(time.Unix(d.result.Checked, 0))
	return elapsed < 0 || elapsed >= time.Duration(d.prefs.Hours)*time.Hour
}

func (s *session) schedule() {
	d := s.desktop
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		d.mu.Lock()
		select {
		case <-d.done:
			d.mu.Unlock()
			return
		default:
		}
		if d.selfDue(time.Now()) {
			_ = d.checkSelf(false)
		}
		if !s.pendingUpdates(time.Now()) && d.due(time.Now()) {
			_ = s.beginUpdates(d.prefs.Auto, updateRequest{}, true)
		}
		d.mu.Unlock()
		select {
		case <-d.done:
			return
		case <-d.wake:
		case <-ticker.C:
		}
	}
}
