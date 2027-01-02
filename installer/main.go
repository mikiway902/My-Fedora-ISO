// The desktop application opens a private window, or exports the offline editor with --html.
package main

import (
	"bytes"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed favorites.json
var catalog []byte

//go:embed editor.html
var page []byte

//go:embed ui
var frontend embed.FS

func render() ([]byte, error) {
	var data bytes.Buffer
	if !json.Valid(catalog) {
		return nil, fmt.Errorf("invalid favorites catalog")
	}
	json.HTMLEscape(&data, catalog)
	html := page
	for _, name := range []string{"theme.css", "panels.html", "panels.js", "profiles.js", "offline.js"} {
		body, err := frontend.ReadFile("ui/" + name)
		if err != nil {
			return nil, err
		}
		html = bytes.Replace(html, []byte("/*"+name+"*/"), body, 1)
	}
	return bytes.Replace(html, []byte("/*CATALOG*/"), data.Bytes(), 1), nil
}

func run() error {
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println(appVersion)
		return nil
	}
	background := len(args) > 0 && args[len(args)-1] == "--background"
	if background {
		args = args[:len(args)-1]
	}
	if len(args) == 1 && args[0] == "--finish-update" {
		return finishUpdate(background)
	}
	var startupID string
	if len(args) == 2 && args[0] == "--after-update" {
		if _, err := hex.DecodeString(args[1]); err != nil || len(args[1]) != 32 {
			return fmt.Errorf("неверный код запуска")
		}
		startupID = args[1]
	}
	background = background && (len(args) == 0 || startupID != "")
	html, err := render()
	if err != nil {
		return err
	}
	browse := len(os.Args) > 2 && os.Args[1] == "--store"
	var profile *favoritesRequest
	if len(os.Args) == 2 && os.Args[1] == "--favorites" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 131073))
		profile = &favoritesRequest{}
		var c favoriteCatalog
		if err != nil || len(raw) > 131072 || json.Unmarshal(raw, profile) != nil ||
			json.Unmarshal(catalog, &c) != nil || profile.Selected == nil ||
			profile.Manual == nil || profile.Presets == nil {
			return fmt.Errorf("неверный профиль")
		}
		if _, err = c.validate(*profile); err != nil {
			return err
		}
	}
	if background || startupID != "" || profile != nil || len(os.Args) == 1 || browse || (len(os.Args) > 2 && os.Args[1] == "--extras") {
		var preselect []string
		var query string
		if browse {
			query, preselect = os.Args[2], os.Args[3:]
		} else if len(os.Args) > 2 && os.Args[1] == "--extras" {
			preselect = os.Args[2:]
		}
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer listener.Close()
		var desktop *desktop
		if background || startupID != "" || len(os.Args) == 1 {
			desktop, err = newDesktop(background)
			if err != nil || desktop == nil {
				return err
			}
			defer desktop.close()
			desktop.startupID = startupID
			if startupID == "" && desktop.current && desktop.prefs.Self && desktop.self.Pending != "" {
				if err := desktop.handoff(); err == nil {
					return nil
				} else {
					// A read-only installation or full disk must not prevent
					// the existing application from opening on every launch.
					desktop.self.Pending = ""
					desktop.self.Checked = time.Now().Unix()
					desktop.self.Error = "Не удалось запустить обновление. " + err.Error()
					_ = writeJSON(desktop.selfPath(), desktop.self)
				}
			}
		}
		err = serve(listener, html, preselect, browse, query, profile, desktop)
		if err == nil && desktop != nil && desktop.restarting {
			return desktop.handoff()
		}
		return err
	}
	if len(os.Args) == 2 && os.Args[1] == "--html" {
		_, err = os.Stdout.Write(html)
		return err
	}
	return fmt.Errorf("usage: %s [--version | --background | --html | --favorites < profile.json | --extras ID ... | --store QUERY [ID ...]]", strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"))
}

func main() {
	if err := run(); err != nil {
		reportError(err)
		os.Exit(1)
	}
}
