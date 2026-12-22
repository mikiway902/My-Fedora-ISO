// The desktop application opens a private window, or exports the offline editor with --html.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
)

//go:embed favorites.json
var catalog []byte

//go:embed editor.html
var page []byte

func render() ([]byte, error) {
	var data bytes.Buffer
	if !json.Valid(catalog) {
		return nil, fmt.Errorf("invalid favorites catalog")
	}
	json.HTMLEscape(&data, catalog)
	return bytes.Replace(page, []byte("/*CATALOG*/"), data.Bytes(), 1), nil
}

func run() error {
	html, err := render()
	if err != nil {
		return err
	}
	background := len(os.Args) == 2 && os.Args[1] == "--background"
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
	if background || profile != nil || len(os.Args) == 1 || browse || (len(os.Args) > 2 && os.Args[1] == "--extras") {
		var preselect []string
		var query string
		if browse {
			query, preselect = os.Args[2], os.Args[3:]
		} else if len(os.Args) > 2 {
			preselect = os.Args[2:]
		}
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		defer listener.Close()
		var desktop *desktop
		if background || len(os.Args) == 1 {
			desktop, err = newDesktop(background)
			if err != nil || desktop == nil {
				return err
			}
			defer desktop.close()
		}
		return serve(listener, html, preselect, browse, query, profile, desktop)
	}
	if len(os.Args) == 2 && os.Args[1] == "--html" {
		_, err = os.Stdout.Write(html)
		return err
	}
	return fmt.Errorf("usage: %s [--background | --html | --favorites < profile.json | --extras ID ... | --store QUERY [ID ...]]", strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"))
}

func main() {
	if err := run(); err != nil {
		reportError(err)
		os.Exit(1)
	}
}
