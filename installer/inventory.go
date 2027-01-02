package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Inventory is read-only. Display metadata is never used as an installation ID.
type installedCopy struct {
	Rollback          string   `json:"rollback,omitempty"`
	Key               string   `json:"key"`
	Title             string   `json:"title"`
	ID                string   `json:"id"`
	Version           string   `json:"version"`
	Source            string   `json:"source"`
	Scope             string   `json:"scope"`
	Path              string   `json:"path"`
	Size              string   `json:"size"`
	Launcher          string   `json:"launcher,omitempty"`
	Note              string   `json:"note,omitempty"`
	Active            bool     `json:"active,omitempty"`
	Ref               string   `json:"ref"`
	Actions           []string `json:"actions,omitempty"`
	Profile           string   `json:"profile,omitempty"`
	Trash             string   `json:"trash,omitempty"`
	native            bool
	aur               bool
	build             string
	managed           bool
	wrapper, redirect string
	binding           string
	flatID            string
}
type inventoryReport struct {
	Backups []snapshotInfo  `json:"backups,omitempty"`
	Items   []installedCopy `json:"items"`
	Errors  []string        `json:"errors"`
}

const (
	personal = "Пользователь"
	machine  = "Система"
)

func (s *session) listInstalled(w http.ResponseWriter) {
	if !s.scanning.CompareAndSwap(false, true) {
		http.Error(w, "busy", http.StatusConflict)
		return
	}
	defer s.scanning.Store(false)
	w.Header().Set("Content-Type", "application/json")
	t := host(s.run)
	r := t.installedApps()
	r.Backups = snapshots()
	json.NewEncoder(w).Encode(r)
}

func (r *inventoryReport) issue(src string, err error) {
	r.Errors = append(r.Errors, src+" · "+err.Error())
}
func displaySize(n int64) string {
	if n <= 0 {
		return ""
	}
	if n < 1024 {
		return fmt.Sprintf("%d Б", n)
	}
	size := float64(n)
	for _, unit := range []string{"КиБ", "МиБ", "ГиБ", "ТиБ"} {
		size /= 1024
		if size < 1024 {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
	}
	return ""
}

// Prefer stable catalog keys when an app appears in both lists.
func catalogIndex(c sourceCatalog, sources ...string) map[string]string {
	index := map[string]string{}
	for key, title := range c.Titles {
		if title == "" {
			continue
		}
		kind, id, _ := strings.Cut(key, ":")
		for _, src := range sources {
			name := c.Apps[key][src]
			if kind == src {
				name = id
			}
			if name != "" && (index[name] == "" || key > index[name]) {
				index[name] = key
			}
		}
	}
	return index
}

func (t target) installedApps() inventoryReport {
	r := inventoryReport{Items: []installedCopy{}}
	c, err := sourcesFor(t)
	if err != nil {
		r.issue("Каталог", err)
		return r
	}
	if t.platform == "windows" {
		t.windowsApps(&r, c)
		t.actions(&r, c)
		return r
	}
	if t.has("rpm") {
		byName := catalogIndex(c, "rpm", "ghrpm", "zypper")
		out, err := t.run("rpm", "-qa", "--qf", "%{NAME}\\t%{EVR}\\t%{ARCH}\\t%{SIZE}\\n")
		if err != nil {
			r.issue("RPM", err)
		}
		versions := map[string]string{}
		for _, line := range strings.Split(out, "\n") {
			f := strings.Split(line, "\t")
			if len(f) == 4 && f[2] == t.linuxArch() {
				versions[f[0]] = f[1]
			}
			if len(f) != 4 || byName[f[0]] == "" {
				continue
			}
			size, _ := strconv.ParseInt(f[3], 10, 64)
			key := byName[f[0]]
			r.Items = append(r.Items, installedCopy{Key: key, Title: c.Titles[key], ID: f[0] + "." + f[2], Version: f[1], Source: "RPM", Scope: machine, Size: displaySize(size), Path: systemExecutable(key, f[0]), native: true})
		}
		for i := range r.Items {
			if id, ok := strings.CutPrefix(r.Items[i].Key, "rpm:"); ok {
				r.Items[i].Note, _ = asconStatus(id, versions)
			}
		}
	}
	if t.native == "apt" || t.native == "pacman" {
		src := t.native
		ids := []string{src}
		if src == "apt" {
			ids = append(ids, "ghdeb", "deb", "vendor-deb")
		} else {
			ids = append(ids, "aur")
		}
		versions, err := t.inventory(src, c)
		if err != nil {
			r.issue(sourceNames[src], err)
		}
		for id, key := range catalogIndex(c, ids...) {
			if versions[id] != "" {
				item := installedCopy{Key: key, Title: c.Titles[key], ID: id, Version: versions[id], Source: sourceNames[src], Scope: machine, Path: systemExecutable(key, id), native: true}
				if src == "pacman" && id == c.Apps[key]["aur"] && id != c.Apps[key]["pacman"] {
					item.aur = true
					item.Note = "Имя совпадает с пакетом AUR. Перед обновлением проверьте PKGBUILD в терминале."
					if id == "localsend-bin" {
						item.Path = systemExecutable(key, "localsend")
					}
				}
				r.Items = append(r.Items, item)
			}
		}
	}
	if t.has("flatpak") {
		byID := catalogIndex(c, "flatpak", "canary")
		for _, scope := range []string{"--user", "--system"} {
			out, err := t.run("flatpak", "list", scope, "--app", "--columns=application,name,version,arch,branch,origin,size,active")
			if err != nil {
				r.issue("Flatpak "+scope, err)
				continue
			}
			root, area := os.Getenv("FLATPAK_SYSTEM_DIR"), machine
			if !filepath.IsAbs(root) {
				root = "/var/lib/flatpak"
			}
			if scope == "--user" {
				root, area = os.Getenv("FLATPAK_USER_DIR"), personal
				if !filepath.IsAbs(root) {
					root = filepath.Join(t.dataHome(), "flatpak")
				}
			}
			for _, line := range strings.Split(out, "\n") {
				f := strings.Split(line, "\t")
				if len(f) < 7 || !packageID.MatchString(f[0]) {
					continue
				}
				key := byID[f[0]]
				if key == "" {
					key = "flatpak:" + f[0]
				}
				title := c.Titles[key]
				if title == "" {
					title = f[1]
				}
				if title == "" {
					title = f[0]
				}
				ref := strings.Join([]string{f[0], f[3], f[4]}, "/")
				path := ""
				if validPart(f[3]) && validPart(f[4]) {
					dir := filepath.Join(root, "app", ref, "active")
					if info, err := os.Stat(dir); err == nil && info.IsDir() {
						path = dir
					}
				}
				source := "Flatpak"
				if f[5] != "" {
					source += " · " + f[5]
				}
				build := ""
				if len(f) > 7 {
					build = f[7]
				}
				r.Items = append(r.Items, installedCopy{build: build, Key: key, Title: title, ID: ref, Version: f[2], Source: source, Scope: area, Size: f[6], Path: path, flatID: f[0]})
			}
		}
	}
	if filepath.IsAbs(t.home) {
		t.localApps(&r, c)
		t.markLaunchers(r.Items)
	}
	t.actions(&r, c)
	return r
}

func validPart(s string) bool { return s != "" && s != "." && s != ".." && filepath.Base(s) == s }

func (t target) localApps(r *inventoryReport, c sourceCatalog) {
	var records map[string]receipt
	if err := readJSON(receiptPath(), &records); err != nil {
		r.issue("Версии AppImage", err)
	}
	aliases := map[string]string{}
	var names []string
	for k, row := range c.Apps {
		id := strings.ToLower(appImageID(k, row))
		if id != "" && c.Titles[k] != "" {
			if aliases[id] == "" {
				names = append(names, id)
			}
			if k > aliases[id] {
				aliases[id] = k
			}
		}
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for _, dir := range []string{"Applications", ".local/bin"} {
		files, err := os.ReadDir(filepath.Join(t.home, dir))
		if err != nil && !os.IsNotExist(err) {
			r.issue(dir, err)
		}
		for _, entry := range files {
			name := entry.Name()
			stem, ok := strings.CutSuffix(strings.ToLower(name), ".appimage")
			if !ok || entry.IsDir() {
				continue
			}
			path := filepath.Join(t.home, dir, name)
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			key, title := "image:"+stem, name
			for _, id := range names {
				if stem == id || strings.HasPrefix(stem, id+"-") {
					key = aliases[id]
					title = c.Titles[key]
					break
				}
			}
			item := installedCopy{Key: key, Title: title, ID: name, Source: "AppImage", Scope: personal, Path: path, Size: displaySize(info.Size())}
			if rec := records[key]; rec.Source == "appimage" && dir == "Applications" && name == c.Apps[key]["appimage"]+".AppImage" {
				if hash, e := fileDigest(path); e == nil && hash == rec.SHA256 {
					item.Version = rec.Version
					item.managed = true
					item.build = hash
				} else {
					item.Note = "Файл изменён или недоступен для проверки"
				}
			}
			r.Items = append(r.Items, item)
		}
	}
	if t.discordLocal() {
		version, err := t.discordVersion()
		if err != nil {
			r.issue("Discord", err)
		}
		r.Items = append(r.Items, installedCopy{Key: discordKey, Title: "Discord", ID: "discord", Source: "Discord Stable", Scope: personal, Version: version, Path: filepath.Join(t.discordDir(), "discord")})
	}
	if t.hasMathcad() {
		r.Items = append(r.Items, installedCopy{Key: "local:mathcad15", Title: "PTC Mathcad 15", Source: "Локальный ярлык", ID: "io.local.Mathcad15", Scope: personal, Path: filepath.Join(t.dataHome(), "mathcad15/bin/mathcad15"), Note: "Найден ярлык Wine. Установку и лицензию проверьте в Mathcad."})
	}
	t.customLaunchers(r, c)
}

// Read registered desktop applications without invoking uninstall commands.
const listWindowsApps = `$ErrorActionPreference='Stop'
[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)
$apps=foreach($root in 'HKCU:\Software','HKLM:\Software','HKLM:\Software\WOW6432Node'){
 Get-ItemProperty "$root\Microsoft\Windows\CurrentVersion\Uninstall\*" -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -and !$_.SystemComponent } | ForEach-Object {
  [PSCustomObject]@{Title=[string]$_.DisplayName;Version=[string]$_.DisplayVersion;Path=[string]$_.InstallLocation;ID=[string]$_.PSChildName;User=$root.StartsWith('HKCU');KB=[long]$_.EstimatedSize}
 }
}
# Read only Start menu links on local drives. Never execute a target, read
# shortcut arguments, run uninstall commands or persist a shortcut.
$links = try {
 $shell = New-Object -ComObject WScript.Shell
 foreach ($menu in 'Programs','CommonPrograms') {
  $dir=[Environment]::GetFolderPath($menu)
  if ($dir -notmatch '^[A-Za-z]:\\') {continue}
  Get-ChildItem -LiteralPath $dir -Filter '*.lnk' -File -Recurse -ErrorAction SilentlyContinue | Sort-Object FullName | ForEach-Object {
   try {
    $target=[string]$shell.CreateShortcut($_.FullName).TargetPath
    if ($target -match '^[A-Za-z]:\\.+\.exe$' -and [System.IO.File]::Exists($target)) {
     [PSCustomObject]@{Link=$_.FullName;Target=$target;User=($menu -eq 'Programs')}
    }
   } catch {}
  }
 }
} catch { @() }
ConvertTo-Json -Compress -InputObject (@($apps)+@($links))`

func (t target) windowsApps(r *inventoryReport, c sourceCatalog) {
	if !t.has("powershell.exe") {
		r.issue("Windows", fmt.Errorf("PowerShell недоступен"))
		return
	}
	out, err := t.run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", listWindowsApps)
	var rows []windowsRow
	if err == nil {
		err = json.Unmarshal([]byte(out), &rows)
	}
	if err != nil {
		r.issue("Реестр Windows", err)
	} else {
		for _, a := range rows {
			if a.Title == "" {
				continue
			}
			scope := machine
			if a.User {
				scope = personal
			}
			r.Items = append(r.Items, installedCopy{Key: "windows:" + strings.ToLower(a.Title), Title: a.Title, ID: a.ID, Source: "Реестр Windows", Scope: scope, Version: a.Version, Path: a.Path, Size: displaySize(a.KB * 1024)})
		}
	}
	if t.has("winget") && err == nil {
		t.matchWinGet(r, c)
	}
	windowsLinks(r.Items, rows)
	if t.has("scoop") || t.has("scoop.cmd") {
		versions, err := nativeVersions(t.run, "scoop")
		if err != nil {
			r.issue("Scoop", err)
			return
		}
		ids := catalogIndex(c, "scoop")
		for id, v := range versions {
			title := c.Titles[ids[id]]
			if title == "" {
				title = filepath.Base(id)
			}
			key := ids[id]
			if key == "" {
				key = "windows:" + strings.ToLower(title)
			}
			r.Items = append(r.Items, installedCopy{Key: key, Title: title, ID: id, Source: "Scoop", Version: v})
		}
	}
}

func (t target) hasMathcad() bool {
	if t.platform != "linux" || !filepath.IsAbs(t.home) {
		return false
	}
	exe := filepath.Join(t.dataHome(), "mathcad15/bin/mathcad15")
	return executable(exe) && launchPath(desktopCommand(smallText(filepath.Join(t.dataHome(), "applications/io.local.Mathcad15.desktop")))) == exe
}
