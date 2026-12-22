package main

import (
	"fmt"
	"strings"
)

// Read-back is scoped to the same manager and installation as the
// reviewed action. A missing row is not evidence that an upgrade succeeded.
type versionCheck func(component) error

func rpmVersions(run runner) (map[string]string, error) {
	// DNF reports epoch:version-release. EVR retains nonzero epochs.
	out, err := run("rpm", "-qa", "--qf", "%{NAME}\\t%{EVR}\\n")
	if err != nil {
		return nil, err
	}
	installed := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		id, v, ok := strings.Cut(line, "\t")
		if ok && id != "" && v != "" {
			installed[id] = v
		}
	}
	return installed, nil
}

func nativeVersions(run runner, src string) (map[string]string, error) {
	var out string
	var err error
	switch src {
	case "apt":
		out, err = run("dpkg-query", "-W", "-f=${Package}\\t${Version}\\t${db:Status-Status}\\n")
	case "pacman", "aur":
		out, err = run("pacman", "-Q")
	case "scoop":
		out, err = scoop(run, "list", "")
	default:
		return nil, fmt.Errorf("нет проверки для %s", src)
	}
	if err != nil {
		return nil, fmt.Errorf("проверка установленных программ (%s) · %w", sourceNames[src], err)
	}
	versions := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || src == "apt" && (len(f) != 3 || f[2] != "installed") || src == "scoop" && len(f) != 2 {
			continue
		}
		versions[f[0]] = f[1]
	}
	return versions, nil
}

func verifiedVersion(item component, got string) error {
	if got == "" {
		return fmt.Errorf("после обновления пакет %s не найден", item.id)
	}
	if item.Next == "" || got != item.Next || got == item.Current {
		return fmt.Errorf("версия не подтверждена · ожидалась %s, установлена %s", item.Next, got)
	}
	return nil
}

func readBack(run runner, src, scope string) versionCheck {
	var versions map[string]string
	var flat map[string]component
	var err error
	switch src {
	case "flatpak":
		flat, err = installedFlathub(run, scope)
	case "rpm", "zypper":
		versions, err = rpmVersions(run)
	case "winget":
		return func(item component) error {
			out, err := run("winget", "list", "--id", item.id, "--exact", "--scope", scope, "--source", "winget", "--disable-interactivity")
			if err != nil {
				return fmt.Errorf("не удалось подтвердить версию · %w", err)
			}
			for _, line := range strings.Split(out, "\n") {
				f := strings.Fields(line)
				for i := 1; i+1 < len(f); i++ {
					if f[i] == item.id {
						return verifiedVersion(item, f[i+1])
					}
				}
			}
			return verifiedVersion(item, "")
		}
	default:
		versions, err = nativeVersions(run, src)
	}
	return func(item component) error {
		if err != nil {
			return fmt.Errorf("не удалось подтвердить обновление · %w", err)
		}
		if src != "flatpak" {
			return verifiedVersion(item, versions[item.id])
		}
		got, ok := flat[item.id]
		if !ok {
			return fmt.Errorf("после обновления %s не найден в выбранной установке Flathub", item.id)
		}
		// A Flatpak rebuild may reuse a display version, or omit it entirely.
		if item.Build != "" && item.Build != "-" {
			if got.Build != item.Build {
				return fmt.Errorf("сборка не подтверждена · ожидалась %s, установлена %s", item.Build, got.Build)
			}
			return nil
		}
		return verifiedVersion(item, got.Current)
	}
}
