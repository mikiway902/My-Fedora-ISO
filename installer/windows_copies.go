package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

type windowsRow struct {
	Title, Version, Path, ID, Link, Target string
	User                                   bool
	KB                                     int64
}

// Parse local drive paths even when the inventory tests run on Linux.
// A folder is a match only on a full path component boundary.
func windowsLocalPath(raw string) string {
	raw = strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if len(raw) < 4 || raw[1:3] != ":/" || !(raw[0] >= 'A' && raw[0] <= 'Z' || raw[0] >= 'a' && raw[0] <= 'z') ||
		strings.ContainsAny(raw[3:], ":*?\"<>|\x00\r\n") {
		return ""
	}
	lower := strings.ToLower(strings.TrimSuffix(raw, "/"))
	if len(lower) < 4 || path.Clean(lower) != lower {
		return ""
	}
	return lower
}

func windowsLinks(items []installedCopy, rows []windowsRow) {
	// Prefer the user's custom menu entry over a machine-wide link with
	// the same name. An executable under two install roots is ambiguous.
	userLink := map[string]bool{}
	for _, row := range rows {
		if row.User && row.Link != "" {
			userLink[path.Base(windowsLocalPath(row.Link))] = true
		}
	}
	for _, row := range rows {
		link, exe := windowsLocalPath(row.Link), windowsLocalPath(row.Target)
		if !strings.HasSuffix(link, ".lnk") || !strings.HasSuffix(exe, ".exe") || !row.User && userLink[path.Base(link)] {
			continue
		}
		name := path.Base(exe)
		if strings.HasPrefix(name, "unins") || strings.HasPrefix(name, "setup") || strings.HasPrefix(name, "update") || strings.HasPrefix(name, "maintenancetool") {
			continue
		}
		idx := -1
		for i, a := range items {
			root := windowsLocalPath(a.Path)
			if root == "" || !strings.HasPrefix(exe, root+"/") {
				continue
			}
			if idx >= 0 {
				idx = -1
				break
			}
			idx = i
		}
		if idx < 0 {
			continue
		}
		a := &items[idx]
		if a.Launcher == "" {
			a.Launcher = row.Link
		}
		a.binding = digest([]byte(strings.Join([]string{a.binding, link, exe}, "\x00")))
	}
	markActive(items)
}

type wingetRow struct{ title, id, version string }

var winVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9.+_~-]{0,95}$`)

// Accept only complete rows from --source winget. Truncated output is
// insufficient to authorize a change. Ignore option-like version strings.
func knownWinGet(raw string, ids map[string]string) []wingetRow {
	var result []wingetRow
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) > 3 && f[len(f)-1] == "winget" {
			f = f[:len(f)-1]
		}
		for j := len(f) - 2; j >= 1 && j >= len(f)-3; j-- {
			if ids[f[j]] == "" || !packageID.MatchString(f[j]) || !winVersion.MatchString(f[j+1]) || j+2 < len(f) && !winVersion.MatchString(f[j+2]) {
				continue
			}
			title := strings.Join(f[:j], " ")
			if !strings.Contains(title, "…") {
				result = append(result, wingetRow{title, f[j], f[j+1]})
			}
			break
		}
	}
	return result
}
func (a installedCopy) wingetScope() string {
	if a.Scope == personal {
		return "user"
	}
	if a.Scope == machine {
		return "machine"
	}
	return ""
}
func (t target) matchWinGet(r *inventoryReport, c sourceCatalog) {
	ids := catalogIndex(c, "winget")
	for _, scope := range []string{"user", "machine"} {
		out, err := t.run("winget", "list", "--scope", scope, "--source", "winget", "--disable-interactivity")
		if err != nil {
			if !missingWinget(err) {
				r.issue("WinGet "+scope, err)
			}
			continue
		}
		rows := knownWinGet(out, ids)
		counts := map[string]int{}
		matches := map[int][]wingetRow{}
		for _, row := range rows {
			counts[row.id]++
			for i, a := range r.Items {
				if a.Source != "Реестр Windows" || a.wingetScope() != scope || a.Version != row.version || a.ID == "" || !strings.EqualFold(strings.Join(strings.Fields(a.Title), " "), row.title) {
					continue
				}
				matches[i] = append(matches[i], row)
			}
		}
		byID := map[string]int{}
		for _, pairs := range matches {
			for _, row := range pairs {
				byID[row.id]++
			}
		}
		for idx, pairs := range matches {
			if len(pairs) != 1 {
				continue
			}
			row := pairs[0]
			if byID[row.id] != 1 || counts[row.id] != 1 {
				continue
			}
			a := &r.Items[idx]
			a.build = a.ID // stable registry key, never a command argument
			a.ID = row.id
			a.Key = ids[row.id]
			a.Source = "WinGet"
		}
	}
}

func (t target) winGetRun(a installedCopy, verb, version string) error {
	c, err := sourcesFor(t)
	if err != nil {
		return err
	}
	scope := a.wingetScope()
	if t.platform != "windows" || !t.has("winget") || a.Source != "WinGet" || a.build == "" || scope == "" || !packageID.MatchString(a.ID) || c.Apps[a.Key]["winget"] != a.ID || !winVersion.MatchString(version) || !slices.Contains([]string{"upgrade", "uninstall"}, verb) || verb == "uninstall" && version != a.Version {
		return fmt.Errorf("нельзя подтвердить копию WinGet")
	}
	query := []string{"list", "--id", a.ID, "--exact", "--scope", scope, "--source", "winget", "--disable-interactivity"}
	probe, err := t.run("winget", query...)
	if err != nil {
		return err
	}
	rows := knownWinGet(probe, map[string]string{a.ID: a.Key})
	if len(rows) != 1 || rows[0].version != a.Version || !strings.EqualFold(rows[0].title, strings.Join(strings.Fields(a.Title), " ")) {
		return fmt.Errorf("WinGet не подтвердил точную версию и область установки")
	}
	if _, err = t.run("winget", verb, "--id", a.ID, "--exact", "--source", "winget", "--scope", scope, "--version", version, "--disable-interactivity"); err != nil {
		return err
	}
	if verb == "uninstall" {
		_, err := t.run("winget", query...)
		if !missingWinget(err) {
			return fmt.Errorf("WinGet не подтвердил отсутствие выбранной копии")
		}
	}
	return nil
}
func (t target) winGetChange(a installedCopy, op string) (copyChange, error) {
	scope := a.wingetScope()
	if op != "update" || scope == "" {
		return copyChange{}, fmt.Errorf("действие WinGet недоступно")
	}
	items, err := wingetUpdates(t.run, scope)
	if err != nil {
		return copyChange{}, err
	}
	for _, u := range items {
		if u.id == a.ID && u.Current == a.Version && u.Next != u.Current && winVersion.MatchString(u.Next) {
			return copyChange{"WinGet · " + a.ID + " · " + a.Version + " → " + u.Next, func() error { return t.winGetRun(a, "upgrade", u.Next) }, func(b installedCopy) bool {
				return b.Source == a.Source && b.ID == a.ID && b.Scope == a.Scope && b.Version == u.Next
			}}, nil
		}
	}
	return copyChange{}, fmt.Errorf("нет подтверждённого обновления WinGet")
}
