package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func (t target) dataHome() string {
	if dir := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(t.home, ".local/share")
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}
func systemExecutable(key, id string) string {
	path := filepath.Join("/usr/bin", id)
	switch key {
	case "rpm:7zip":
		path = "/usr/bin/7z"
	case "cli:ripgrep":
		path = "/usr/bin/rg"
	case piKey:
		path = "/opt/PI-Desktop/pi-desktop"
	case dshKey:
		path = "/opt/DeepSeek Harness/deepseek-harness"
	case happKey:
		path = "/opt/happ/bin/Happ"
	}
	if executable(path) {
		return path
	}
	return ""
}

func smallText(path string) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256*1024 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// Recognize the known wrapper templates as data. Never source or run them.
// Changing the commands invalidates detection even when file names still match.
var piVariant = regexp.MustCompile(`model-labels-([0-9]+\.[0-9]+\.[0-9]+)`)
var piDigest = regexp.MustCompile(`[0-9a-f]{64}`)

func (t target) piLaunchTarget(script, original string) (string, string) {
	variant := piVariant.FindStringSubmatch(script)
	digest := piDigest.FindString(script)
	normalized := piDigest.ReplaceAllString(piVariant.ReplaceAllString(script, "model-labels-VERSION"), "HASH")
	if len(variant) != 2 || digest == "" || fmt.Sprintf("%x", sha256.Sum256([]byte(normalized))) != "15032149e376d06e2a2b59d595d5c104893ca0f94a9b96371487c37bcdfa4e1e" {
		return "", ""
	}
	app := filepath.Join(filepath.Dir(original), variant[0], "AppRun")
	if executable(app) {
		sum, err := fileDigest(original)
		if err != nil {
			return "", ""
		}
		if sum == digest {
			return app, variant[1]
		}
	}
	if executable(original) {
		return original, ""
	}
	return "", ""
}

func (t target) dshLaunchTarget(path string) string {
	const base = "/opt/DeepSeek Harness/"
	dir := filepath.Join(t.home, ".local/lib/deepseek-harness-wasm")
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != filepath.Join(dir, "launch") || fmt.Sprintf("%x", sha256.Sum256([]byte(smallText(path)))) != "37b8230260bf621d34fdbc296e383af625a9836eb8b3193cff2f3cfa4c2ab74b" {
		return ""
	}
	local := filepath.Join(dir, "deepseek-harness")
	origin := smallText(filepath.Join(dir, "origin.stat"))
	if origin != "" && t.has("stat") {
		out, err := t.run("stat", "--printf=%d:%i:%s:%y:%z\\n", base+"deepseek-harness", base+"resources/app.asar")
		if err == nil && out == origin {
			return local
		}
	}
	for _, part := range []string{"resources/app.asar", "deepseek-harness"} {
		systemHash, e := fileDigest(base + part)
		localHash, f := fileDigest(filepath.Join(dir, part))
		if e != nil || f != nil {
			return ""
		}
		if systemHash != localHash {
			return base + "deepseek-harness"
		}
	}
	return local
}

func (t target) customLaunchers(r *inventoryReport, c sourceCatalog) {
	original := filepath.Join(t.home, ".local/opt/pi-desktop/PI-Desktop.AppImage")
	if info, err := os.Stat(original); err == nil && info.Mode().IsRegular() {
		item := installedCopy{Key: piKey, Title: c.Titles[piKey], ID: "PI-Desktop.AppImage", Scope: personal, Source: "AppImage", Path: original, Size: displaySize(info.Size())}
		wrapper := filepath.Join(t.home, ".local/bin/pi-desktop")
		if executable(wrapper) {
			dest, v := t.piLaunchTarget(smallText(wrapper), original)
			item.wrapper = wrapper
			item.redirect = dest
			if v != "" {
				item.Note = "Локальные изменения · model-labels-" + v + " · исходный файл " + original
				item.Path = dest
				item.Source = "PI Desktop · локальная сборка"
				item.Size = ""
			} else if dest == "" {
				item.Note = "Не удалось проверить обёртку запуска"
			}
		}
		r.Items = append(r.Items, item)
	}
	local := filepath.Join(t.home, ".local/lib/deepseek-harness-wasm/deepseek-harness")
	if executable(local) {
		wrapper := filepath.Join(t.home, ".local/bin/deepseek-harness")
		item := installedCopy{Key: dshKey, Title: c.Titles[dshKey], ID: "deepseek-harness-wasm", Scope: personal, Path: local, Source: "DSH Desktop · локальная сборка"}
		if executable(wrapper) {
			item.wrapper = wrapper
			item.redirect = t.dshLaunchTarget(wrapper)
			if item.redirect == "" {
				item.Note = "Не удалось проверить обёртку запуска"
			}
			if item.redirect == local {
				for _, other := range r.Items {
					if other.Key == dshKey && other.native {
						item.Note = "На основе системного пакета " + other.Version
					}
				}
			}
		}
		r.Items = append(r.Items, item)
	}
}

func desktopCommand(raw string) string {
	inEntry := false
	command := ""
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inEntry = line == "[Desktop Entry]"
			continue
		}
		if !inEntry {
			continue
		}
		if line == "Hidden=true" || line == "NoDisplay=true" || line == "DBusActivatable=true" {
			return ""
		}
		if strings.HasPrefix(line, "Exec=") {
			command = strings.TrimSpace(strings.TrimPrefix(line, "Exec="))
		}
	}
	return command
}

// Parse the Desktop Entry Exec field as data. The only generic wrapper we
// unwrap is env with plain assignments. Never evaluate shell expressions.
var envAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

func desktopArgs(command string) []string {
	command = strings.ReplaceAll(command, `\\`, `\`)
	var args []string
	var word strings.Builder
	quoted, escaped := false, false
	for _, r := range command {
		switch {
		case escaped:
			if !strings.ContainsRune("\\\"$` ", r) {
				return nil
			}
			word.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && (r == ' ' || r == '\t'):
			if word.Len() != 0 {
				args = append(args, word.String())
				word.Reset()
			}
		case r == '\n' || r == '\r' || r == 0:
			return nil
		default:
			word.WriteRune(r)
		}
	}
	if quoted || escaped {
		return nil
	}
	if word.Len() != 0 {
		args = append(args, word.String())
	}
	if len(args) > 0 && (args[0] == "env" || args[0] == "/usr/bin/env" || args[0] == "/bin/env") {
		args = args[1:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		for len(args) > 0 && envAssignment.MatchString(args[0]) {
			name, _, _ := strings.Cut(args[0], "=")
			if name == "PATH" || strings.HasPrefix(name, "LD_") {
				return nil
			}
			args = args[1:]
		}
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil
	}
	switch filepath.Base(args[0]) {
	case "sh", "bash", "zsh", "fish", "dash", "env", "pkexec", "sudo", "flatpak-spawn":
		return nil
	}
	args[0] = strings.ReplaceAll(args[0], "%%", "%")
	return args
}
func launchPath(command string) string {
	args := desktopArgs(command)
	if len(args) == 0 {
		return ""
	}
	path := args[0]
	if !filepath.IsAbs(path) {
		if filepath.Base(path) != path {
			return ""
		}
		path, _ = exec.LookPath(path)
	}
	if !filepath.IsAbs(path) || !executable(path) {
		return ""
	}
	return filepath.Clean(path)
}

// Respect XDG precedence by desktop ID, including hidden user overrides.
// Only a single matching destination per application gets the active badge.
func (t target) markLaunchers(items []installedCopy) {
	roots := filepath.SplitList(os.Getenv("XDG_DATA_DIRS"))
	if len(roots) == 0 {
		roots = []string{"/usr/local/share", "/usr/share"}
	}
	roots = append([]string{t.dataHome()}, roots...)
	seen := map[string]bool{}
	redirects := map[string]string{}
	byPath := map[string][]int{}
	byFlat := map[string][]int{}
	for i, a := range items {
		if a.wrapper != "" {
			redirects[a.wrapper] = a.redirect
			items[i].binding = digest([]byte(smallText(a.wrapper)))
		}
		if a.Path != "" && a.flatID == "" {
			path, err := filepath.EvalSymlinks(a.Path)
			if err == nil {
				byPath[path] = append(byPath[path], i)
			}
		}
		if a.flatID != "" {
			byFlat[a.flatID] = append(byFlat[a.flatID], i)
		}
	}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			continue
		}
		dir := filepath.Join(root, "applications")
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			name := entry.Name()
			if seen[name] || !strings.HasSuffix(name, ".desktop") || entry.IsDir() {
				continue
			}
			seen[name] = true
			link := filepath.Join(dir, name)
			raw := smallText(link)
			cmd := desktopCommand(raw)
			bind := func(idx int, target string) {
				a := &items[idx]
				a.Launcher = link
				a.binding = digest([]byte(strings.Join([]string{a.binding, link, raw, target}, "\x00")))
			}
			path := launchPath(cmd)
			if path == "" {
				continue
			}
			if dest, ok := redirects[path]; ok {
				path = dest
			}
			if path == "" {
				continue
			}
			if filepath.Base(path) == "flatpak" {
				fields := desktopArgs(cmd)
				if len(fields) < 3 || fields[1] != "run" {
					continue
				}
				for _, f := range fields[2:] {
					candidates := byFlat[f]
					if len(candidates) == 0 {
						continue
					}
					for _, idx := range candidates {
						a := items[idx]
						parts := strings.Split(a.ID, "/")
						if len(parts) != 3 {
							continue
						}
						matches := true
						for _, arg := range fields[2:] {
							if strings.HasPrefix(arg, "--branch=") && arg != "--branch="+parts[2] || strings.HasPrefix(arg, "--arch=") && arg != "--arch="+parts[1] || arg == "--system" && a.Scope != machine || arg == "--user" && a.Scope != personal {
								matches = false
							}
						}
						if matches {
							bind(idx, path)
						}
					}
					break
				}
				continue
			}
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				continue
			}
			for _, idx := range byPath[real] {
				bind(idx, real)
			}
		}
	}
	markActive(items)
}

func markActive(items []installedCopy) {
	counts := map[string]int{}
	for _, a := range items {
		if a.Launcher != "" {
			counts[a.Key]++
		}
	}
	for i, a := range items {
		items[i].Active = a.Launcher != "" && counts[a.Key] == 1
	}
}
