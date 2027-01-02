package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var errAppRunning = errors.New("приложение запущено, закройте его полностью, включая трей")

type processes struct {
	names map[string]bool
	paths []string
	flat  map[string]bool
}

func (p *processes) addExe(path string) {
	if path == "" {
		return
	}
	path = strings.TrimSuffix(path, " (deleted)")
	name := strings.ToLower(filepath.Base(path))
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".exe"), ".appimage")
	p.names[name] = true
	p.paths = append(p.paths, path)
}

const windowsProcesses = "Get-Process | Select-Object -ExpandProperty ProcessName"

func activeProcesses(t target) processes {
	p := processes{names: map[string]bool{}, flat: map[string]bool{}}
	if t.platform != runtime.GOOS {
		return p
	}
	if t.platform == "windows" {
		if t.has("powershell.exe") {
			out, err := t.run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsProcesses)
			if err == nil {
				for _, v := range strings.Split(out, "\n") {
					p.addExe(strings.TrimSpace(v))
				}
			}
		}
		return p
	}
	// Executables and Flatpak IDs only. Never read arbitrary command lines,
	// process environments, open files or window titles.
	entries, _ := filepath.Glob("/proc/[0-9]*/exe")
	for _, link := range entries {
		exe, err := os.Readlink(link)
		if err != nil {
			continue
		}
		p.addExe(exe)
		meta := smallText(filepath.Join(filepath.Dir(link), "root", ".flatpak-info"))
		if meta != "" {
			inApp := false
			for _, line := range strings.Split(meta, "\n") {
				if strings.HasPrefix(line, "[") {
					inApp = line == "[Application]"
				}
				if inApp && strings.HasPrefix(line, "name=") {
					p.flat[strings.TrimPrefix(line, "name=")] = true
					break
				}
			}
		}
	}
	return p
}

// Package IDs and the actual process names frequently differ. Use complete
// names only. A substring such as "code" must not match an unrelated tool.
var processAliases = map[string][]string{
	"7zip":                              {"7z", "7zz", "7zfm", "7zg"},
	"brave-bin":                         {"brave", "brave-browser"},
	"brave-browser":                     {"brave"},
	"com.discordapp.discord":            {"discord"},
	"com.obsproject.studio":             {"obs", "obs64"},
	"com.visualstudio.code":             {"code"},
	"element-desktop":                   {"element"},
	"gnome-disk-utility":                {"gnome-disks"},
	"heroic-games-launcher":             {"heroic"},
	"heroic-games-launcher-bin":         {"heroic"},
	"io.github.compass_browser.compass": {"compass"},
	"joplin-desktop":                    {"joplin"},
	"libreoffice":                       {"soffice", "soffice.bin"},
	"localsend":                         {"localsend_app"},
	"localsend-bin":                     {"localsend", "localsend_app"},
	"md.obsidian.obsidian":              {"obsidian"},
	"nextcloud-client":                  {"nextcloud"},
	"obs-studio":                        {"obs", "obs64"},
	"obsidian-bin":                      {"obsidian"},
	"org.keepassxc.keepassxc":           {"keepassxc"},
	"org.localsend.localsend_app":       {"localsend", "localsend_app"},
	"org.telegram.desktop":              {"telegram"},
	"postman-bin":                       {"postman"},
	"ripgrep":                           {"rg"},
	"ripgrep.msvc":                      {"rg"},
	"signal-desktop":                    {"signal"},
	"slack-desktop":                     {"slack"},
	"steam-installer":                   {"steam"},
	"telegram-desktop":                  {"telegram"},
	"telegramdesktop":                   {"telegram"},
	"visual-studio-code-bin":            {"code"},
	"visualstudiocode":                  {"code"},
	"vivaldi-stable":                    {"vivaldi", "vivaldi-bin"},
	"vscode":                            {"code"},
	"vscodium-bin":                      {"codium"},
	"wezterm":                           {"wezterm-gui"},
	"zed-editor":                        {"zed"},
	"zotero-bin":                        {"zotero"},
}

func (p processes) busy(id, path string) bool {
	name := strings.TrimSuffix(strings.ToLower(id), ".appimage")
	if name != "" && p.names[name] {
		return true
	}
	for _, alias := range processAliases[name] {
		if p.names[alias] {
			return true
		}
	}
	if filepath.IsAbs(path) {
		for _, exe := range p.paths {
			if exe == path || strings.HasPrefix(exe, path+string(os.PathSeparator)) {
				return true
			}
		}
	}
	return false
}
func (p processes) updating(a component) bool {
	if a.manager == "scoop" {
		// Scoop uses bucket/package, whereas Flatpak uses ID/arch/branch.
		return p.busy(filepath.Base(a.id), "")
	}
	id, _, _ := strings.Cut(a.id, "/")
	if a.manager == "flatpak" || strings.HasPrefix(a.Key, "release:canary:") {
		return p.flat[id] || p.busy(id, "")
	}
	if a.manager == "winget" {
		_, leaf, _ := strings.Cut(id, ".")
		if p.busy(leaf, "") {
			return true
		}
	}
	return p.busy(id, "")
}
func (p processes) copyBusy(a installedCopy) bool {
	if a.flatID != "" {
		return p.flat[a.flatID] || p.busy(a.flatID, "")
	}
	id := a.ID
	if a.Source == "Scoop" {
		id = filepath.Base(id)
	}
	if a.Source == "WinGet" && p.updating(component{id: a.ID, manager: "winget"}) {
		return true
	}
	if a.Source == "RPM" {
		if at := strings.LastIndexByte(id, '.'); at > 0 {
			id = id[:at]
		}
	}
	return p.busy(id, a.Path)
}

type queuedUpdate struct {
	Item    component
	Auto    bool
	Expires time.Time
}

func (d *desktop) waitingTitles() []string {
	var titles []string
	for _, q := range d.waiting {
		titles = append(titles, q.Item.Title)
	}
	slices.Sort(titles)
	return titles
}

// Hold only the reviewed identity in memory. A fresh scan supplies all
// executable arguments, exactly as with the original manual selection.
func (s *session) pendingUpdates(now time.Time) bool {
	d := s.desktop
	if len(d.waiting) == 0 || d.running != "" || d.restarting {
		return false
	}
	active := activeProcesses(host(s.run))
	var retry updateRequest
	for key, q := range d.waiting {
		if !q.Expires.After(now) || q.Auto && !d.prefs.Auto {
			delete(d.waiting, key)
			continue
		}
		if !active.updating(q.Item) {
			retry.Keys = append(retry.Keys, key)
		}
	}
	if len(retry.Keys) == 0 {
		return false
	}

	return s.startUpdates(true, retry, false, true) == nil
}
func (s *session) applyUpdates(t target, report *updateReport, selected map[string]component, automatic bool, retries map[string]queuedUpdate) {
	d := s.desktop
	active := activeProcesses(t)
	checked := time.Now()
	for i, item := range report.Items {
		if q, ok := retries[item.Key]; ok && q.Auto {
			report.Items[i].silentRetry = true
		}
	}
	backup := t.backupBeforeUpdate()
	report.applyChecked(s.run, selected, automatic, func(item component) error {
		retry, wasQueued := retries[item.Key]
		if wasQueued && retry.Auto && !item.Auto {
			return fmt.Errorf("фоновое обновление больше не разрешено")
		}
		// Another app may have started while an earlier transaction ran.
		if time.Since(checked) >= time.Second {
			active = activeProcesses(t)
			checked = time.Now()
		}
		if active.updating(item) {
			if !wasQueued {
				retry = queuedUpdate{Item: item, Auto: automatic, Expires: time.Now().Add(6 * time.Hour)}
			}
			retry.Item.custom = nil
			d.mu.Lock()
			if d.waiting == nil {
				d.waiting = map[string]queuedUpdate{}
			}
			d.waiting[item.Key] = retry
			d.mu.Unlock()
			return errAppRunning
		}
		return backup(item)
	})
}
