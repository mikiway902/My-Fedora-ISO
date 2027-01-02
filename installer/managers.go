package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func (t target) inventory(src string, c sourceCatalog) (map[string]string, error) {
	m := map[string]string{}
	var out string
	var err error
	switch src {
	case "rpm", "zypper":
		if t.platform == "linux" && t.has("rpm") {
			out, err = t.run("rpm", "-qa", "--qf", "%{NAME}\\t%{VERSION}-%{RELEASE}\\n")
		}
	case "apt", "pacman", "aur", "scoop":
		tool := map[string]string{"apt": "dpkg-query", "pacman": "pacman", "aur": "pacman", "scoop": "scoop"}[src]
		if !t.has(tool) && !(src == "scoop" && t.has("scoop.cmd")) {
			return m, nil
		}
		return nativeVersions(t.run, src)
	case "flatpak":
		if t.has("flatpak") {
			out, err = t.run("flatpak", "list", "--app", "--columns=application")
		}
	case "appimage":
		if t.home == "" {
			return nil, fmt.Errorf("не удалось определить домашний каталог")
		}
		for _, dir := range []string{"Applications", ".local/bin"} {
			files, _ := os.ReadDir(filepath.Join(t.home, dir))
			for _, f := range files {
				name := strings.ToLower(f.Name())
				if !strings.HasSuffix(name, ".appimage") {
					continue
				}
				for k := range c.Apps {
					id := appImageID(k, c.Apps[k])
					if id == "" {
						continue
					}
					if !f.IsDir() && (name == id+".appimage" || strings.HasPrefix(name, id+"-")) {
						m[id] = "present"
					}
				}
			}
		}
	case "winget":
		if t.has("winget") {
			out, err = t.run("winget", "list", "--source", "winget", "--disable-interactivity")
			if missingWinget(err) {
				return m, nil
			}
			for _, line := range strings.Split(out, "\n") {
				f := strings.Fields(line)
				for i := 1; i < len(f)-1; i++ {
					if packageID.MatchString(f[i]) && strings.IndexFunc(f[i], func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0 {
						m[f[i]] = f[i+1]
						break
					}
				}
			}
			return m, err
		}
	case "exe", "msi":
		if t.has("powershell.exe") {
			out, err = t.run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsInventory)
		}
	default:
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("проверка установленных программ (%s) · %w", sourceNames[src], err)
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		v := "present"
		if len(f) > 1 {
			v = f[1]
		}
		m[f[0]] = v
	}
	return m, nil
}

func missingWinget(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, code := range []string{"0x8a150014", "2316632084", "0x8a150010", "2316632080"} {
		if strings.Contains(msg, code) {
			return true
		}
	}
	return false
}

const windowsInventory = `$ErrorActionPreference='Stop'
 Get-ItemProperty 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*' -ErrorAction SilentlyContinue | ForEach-Object {
 if ($_.DisplayName -match '^(Obsidian|KeePassXC)( |$)') { $Matches[1].ToLower()+' '+$_.DisplayVersion } }
 exit 0`

func scoop(run runner, action, id string) (string, error) {
	// Source and ID are constants from the embedded mapping, never UI input.
	script := map[string]string{
		"list":    `scoop list | ForEach-Object { $_.Source+'/'+$_.Name+' '+$_.Version }`,
		"status":  `scoop status | ForEach-Object { $_.Name+' '+$_.'Installed Version'+' '+$_.'Latest Version' }`,
		"info":    `$p=scoop bucket list | Where-Object Name -eq '` + strings.Split(id, "/")[0] + `'; if($p){$item=scoop cat '` + id + `' | ConvertFrom-Json; if($item.version){'found'}}`,
		"install": "scoop install '" + id + "'",
		"update":  "scoop update '" + filepath.Base(id) + "'",
	}[action]
	if script == "" || strings.ContainsAny(id, "'\r\n") {
		return "", fmt.Errorf("неверная команда Scoop")
	}
	return run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; "+script)
}

type zyppOutput struct {
	Items []struct {
		Name string `xml:"name,attr"`
		Arch string `xml:"arch,attr"`
	} `xml:"search-result>solvable-list>solvable"`
	Updates []struct {
		Name    string `xml:"name,attr"`
		Version string `xml:"edition,attr"`
	} `xml:"update-status>update-list>update"`
}

func exitCode(err error) int {
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}
func (t target) availableNative(src string, ids []string) (map[string]bool, error) {
	m := map[string]bool{}
	if !t.has("pkexec") {
		return m, nil
	}
	var out string
	var err error
	switch src {
	case "rpm":
		out, err = t.run("dnf5", append([]string{"-q", "repoquery", "--available", "--setopt=*.skip_if_unavailable=False", "--arch=" + t.linuxArch() + ",noarch", "--queryformat", "%{name}\n"}, ids...)...)
		for _, id := range strings.Fields(out) {
			m[id] = true
		}
	case "apt":
		if !t.has("apt-cache") || !t.has("apt-get") || !t.has("dpkg-query") {
			return m, nil
		}
		out, err = t.run("apt-cache", append([]string{"policy"}, ids...)...)
		var name string
		for _, line := range strings.Split(out, "\n") {
			if strings.HasSuffix(line, ":") && !strings.HasPrefix(line, " ") {
				name = strings.TrimSuffix(line, ":")
			}
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Candidate: "); ok && v != "(none)" {
				m[name] = true
			}
		}
	case "pacman":
		if !t.has("pacman") {
			return m, nil
		}
		out, err = t.run("pacman", "-Slq")
		for _, id := range strings.Fields(out) {
			m[id] = true
		}
	case "zypper":
		if !t.has("zypper") {
			return m, nil
		}
		out, err = t.run("zypper", append([]string{"--xmlout", "--non-interactive", "--no-refresh", "search", "--details", "--type", "package", "--match-exact"}, ids...)...)
		if exitCode(err) == 104 {
			return m, nil
		}
		if err == nil {
			var data zyppOutput
			err = xml.Unmarshal([]byte(out), &data)
			for _, p := range data.Items {
				if p.Arch == t.linuxArch() || p.Arch == "noarch" {
					m[p.Name] = true
				}
			}
		}
	}
	return m, err
}

func (t target) flatAvailable() (map[string]bool, error) {
	m := map[string]bool{}
	if !t.has("flatpak") {
		return m, nil
	}
	list := func(run runner, scope string) error {
		out, err := run("flatpak", "remote-ls", scope, "--app", "--arch="+t.linuxArch(), "--columns=application,branch", "flathub")
		if err != nil {
			return err
		}
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && f[1] == "stable" {
				m[f[0]] = true
			}
		}
		if len(m) == 0 {
			return fmt.Errorf("пустой ответ Flathub")
		}
		return nil
	}
	err := withFlathub(t.run, list)
	return m, err
}

// Use a private remote for both catalog browsing and plan previews. The
// permanent user remote is added only when an installation is confirmed.
func withFlathub(run runner, list func(runner, string) error) error {
	for _, scope := range []string{"--user", "--system"} {
		exists, err := flathubRemote(run, scope)
		if err != nil {
			return err
		}
		if exists {
			return list(run, scope)
		}
	}
	_, err := temporary(func(dir string) (string, error) {
		run := func(name string, args ...string) (string, error) {
			return commandEnv([]string{"FLATPAK_USER_DIR=" + dir}, name, args...)
		}
		if err := ensureFlathub(run); err != nil {
			return "", err
		}
		return "", list(run, "--user")
	})
	return err
}

func (t target) aurTools() (string, string) {
	for _, helper := range []string{"paru", "yay"} {
		if t.has(helper) {
			for _, term := range []string{"x-terminal-emulator", "konsole", "xterm", "alacritty", "kitty"} {
				if t.has(term) {
					return helper, term
				}
			}
		}
	}
	return "", ""
}
func (r *resolver) probe(key, src, id string) (bool, error) {
	t := r.t
	if src == "discord" {
		ok, err := checkDownload(discordLauncher)
		if !ok || err != nil {
			return ok, err
		}
		v, err := latestDiscord()
		if err != nil {
			return false, err
		}
		r.c.remember(key, t.arch, src, artifact{Version: v})
		return true, nil
	}
	if releaseRepos[key] != "" && t.platform == "linux" {
		if (src == "ghrpm" || src == "ghdeb") && !t.has("pkexec") || src == "ghdeb" && (!t.has("dpkg-deb") || !t.has("apt-get")) || src == "canary" && !t.has("flatpak") {
			return false, nil
		}
		a, err := r.releases.latest(key, t.arch, src)
		if err != nil || a.URL == "" {
			return false, err
		}
		r.c.remember(key, t.arch, src, a)
		return checkDownload(a)
	}
	switch src {
	case "rpm", "apt", "pacman", "zypper", "flatpak":
		if _, ok := r.available[src]; !ok {
			if src == "flatpak" {
				r.available[src], r.errors[src] = t.flatAvailable()
			} else {
				r.available[src], r.errors[src] = t.availableNative(src, r.wanted[src])
			}
		}
		return r.available[src][id], r.errors[src]
	case "winget":
		if !t.has("winget") {
			return false, nil
		}
		out, err := t.run("winget", "show", "--id", id, "--exact", "--source", "winget", "--architecture", map[string]string{"amd64": "x64", "arm64": "arm64"}[t.arch], "--disable-interactivity")
		if missingWinget(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !strings.Contains(out, "["+id+"]") {
			return false, fmt.Errorf("WinGet не подтвердил идентификатор %s", id)
		}
		return true, nil
	case "scoop":
		if (!t.has("scoop") && !t.has("scoop.cmd")) || !t.has("powershell.exe") {
			return false, nil
		}
		out, err := scoop(t.run, "info", id)
		return strings.TrimSpace(out) == "found", err
	case "aur":
		helper, _ := t.aurTools()
		if helper == "" {
			return false, nil
		}
		out, err := t.run(helper, "-Si", "--aur", id)
		return slices.Contains(strings.Fields(out), id), err
	case "deb", "appimage", "exe", "msi":
		if src == "deb" && (!t.has("pkexec") || !t.has("apt-get") || !t.has("dpkg-query")) || (src == "exe" || src == "msi") && !t.has("powershell.exe") {
			return false, nil
		}
		return checkDownload(r.c.Pins[key][t.arch][src])
	}
	return false, fmt.Errorf("неизвестный источник")
}

var errDebConflict = errors.New("Установка остановлена из-за конфликта зависимостей")

// APT simulation runs unprivileged. Keep --no-remove on the real command
// as well in case the solver result changes between preview and execution.
func debPreflight(run runner, file string) error {
	if !filepath.IsAbs(file) || !strings.HasSuffix(file, ".deb") {
		return fmt.Errorf("неверный путь к DEB")
	}
	raw, err := run("apt-get", "--simulate", "install", file)
	if err != nil {
		return fmt.Errorf("APT не подтвердил зависимости DEB · %w", err)
	}
	var removals []string
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && (f[0] == "Remv" || f[0] == "Purg") {
			removals = append(removals, f[1])
		}
	}
	if len(removals) > 0 {
		return fmt.Errorf("%w. APT потребовалось бы удалить пакеты · %s. Проверьте их вручную", errDebConflict, strings.Join(removals, ", "))
	}
	return nil
}

func nativeInstall(run runner, src, id string, upgrade bool) (string, error) {
	var args []string
	switch src {
	case "apt", "deb":
		if src == "deb" {
			if err := debPreflight(run, id); err != nil {
				return "", err
			}
		}
		args = []string{"/usr/bin/apt-get", "-y", "--no-remove", "install"}
		if upgrade && src == "apt" {
			args = append(args, "--only-upgrade")
		}
	case "pacman":
		args = []string{"/usr/bin/pacman", "-S", "--needed", "--noconfirm"}
	case "zypper":
		op := "install"
		if upgrade {
			op = "update"
		}
		args = []string{"/usr/bin/zypper", "--non-interactive", op}
	default:
		return "", fmt.Errorf("неизвестный источник")
	}
	return run("/usr/bin/pkexec", append(args, id)...)
}
