package main

import (
	"fmt"
	"regexp"
	"strings"
)

// Only exact, non-truncated package IDs from the local package manager
// may enter a session's install list. Display text is never a command.
var packageID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+-]*(\.[A-Za-z0-9_+-]+)+$`)

type listing struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Installed   bool   `json:"installed,omitempty"`
}

func flatpakListings(run runner) ([]listing, error) {
	scope := "--user"
	ok, err := flathubRemote(run, scope)
	if err != nil {
		return nil, err
	}
	if !ok {
		scope = "--system"
		ok, err = flathubRemote(run, scope)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("Подключите Flathub в настройках Flatpak и обновите каталог.")
		}
	}
	out, err := run("flatpak", "remote-ls", scope, "--app", "--columns=application,branch,name,description", "flathub")
	if err != nil {
		return nil, err
	}
	installed, err := installedFlatpaks(run)
	if err != nil {
		return nil, err
	}
	var items []listing
	for _, line := range strings.Split(out, "\n") {
		fields := strings.SplitN(line, "\t", 4)
		if len(fields) < 2 || fields[1] != "stable" {
			continue
		}
		app := listing{ID: fields[0], Title: fields[0], Installed: installed[fields[0]]}
		if len(fields) > 2 && fields[2] != "" {
			app.Title = fields[2]
		}
		if len(fields) == 4 {
			app.Description = fields[3]
		}
		items = append(items, app)
	}
	return items, nil
}

func wingetListings(run runner) ([]listing, error) {
	out, err := run("winget", "search", "--query", "", "--source", "winget", "--disable-interactivity")
	if err != nil {
		return nil, err
	}
	var items []listing
	// WinGet localizes headers. With a single source and no query the
	// columns are name, ID, version, and optionally the source.
	started := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !started {
			started = len(line) > 6 && strings.Trim(line, "-") == ""
			continue
		}
		fields := strings.Fields(line)
		if len(fields) > 3 && fields[len(fields)-1] == "winget" {
			fields = fields[:len(fields)-1]
		}
		if len(fields) < 3 {
			continue
		}
		n := len(fields)
		items = append(items, listing{ID: fields[n-2], Title: strings.Join(fields[:n-2], " "), Description: fields[n-1]})
	}
	return items, nil
}

func loadCatalog(platform string, run runner) ([]listing, map[string]extra, error) {
	var items []listing
	var err error
	if platform == "windows" {
		items, err = wingetListings(run)
	} else {
		items, err = flatpakListings(run)
	}
	if err != nil {
		return nil, nil, err
	}
	entries := make(map[string]extra)
	valid := items[:0]
	for _, item := range items {
		if len(item.ID) > 200 || !packageID.MatchString(item.ID) {
			continue
		}
		key, app := "flathub:"+item.ID, extra{Flatpak: item.ID}
		if platform == "windows" {
			key, app = "winget:"+item.ID, extra{Winget: item.ID}
		}
		if _, ok := entries[key]; ok {
			continue
		}
		entries[key] = app
		valid = append(valid, item)
	}
	if len(valid) == 0 {
		return nil, nil, fmt.Errorf("Не удалось прочитать список приложений. Проверьте источник пакетов.")
	}
	return valid, entries, nil
}
