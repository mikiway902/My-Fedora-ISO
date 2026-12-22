package main

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFlatpakDiscovery(t *testing.T) {
	run := func(name string, args ...string) (string, error) {
		if name != "flatpak" {
			t.Fatal(name)
		}
		switch args[0] {
		case "remotes":
			if args[1] == "--user" {
				return "", nil
			}
			return "flathub\thttps://dl.flathub.org/repo/\n", nil
		case "list":
			return "org.kde.kate\n", nil
		case "remote-ls":
			if args[1] != "--system" {
				t.Fatal(args)
			}
			return "org.kde.kate\tstable\tKate\tТекстовый редактор\n" +
				"org.kde.kate\tstable\tKate\norg.example.App\tbeta\tPreview\n" +
				"org.example.Table\tstable\tTable\n--help\tstable\tBad\n" +
				"org.fake.ID//beta\tstable\tBranch\n", nil
		}
		t.Fatal("unexpected command", args)
		return "", nil
	}
	items, apps, err := loadCatalog("linux", run)
	if err != nil || len(items) != 2 || len(apps) != 2 || !items[0].Installed ||
		items[0].Description != "Текстовый редактор" || apps["flathub:org.kde.kate"].Flatpak != "org.kde.kate" {
		t.Fatal(items, apps, err)
	}
}

func TestWingetDiscovery(t *testing.T) {
	run := func(name string, args ...string) (string, error) {
		if name != "winget" || args[0] != "search" || args[2] != "" || args[4] != "winget" {
			t.Fatal(name, args)
		}
		return "Имя  ИД  Версия\r\n------------------\r\n" +
			"Visual Studio Code   Microsoft.VisualStudioCode  1.99.0\r\n" +
			"Kate    KDE.Kate   24.12.0 winget\r\n" +
			"Incomplete ID   Vendor.LongNa…   1.2\r\n" +
			"Invalid   --flag   3\r\n", nil
	}
	items, apps, err := loadCatalog("windows", run)
	if err != nil || len(items) != 2 || items[0].Title != "Visual Studio Code" ||
		apps["winget:KDE.Kate"].Winget != "KDE.Kate" {
		t.Fatal(items, apps, err)
	}
}

func TestStoreIDsRequireDiscovery(t *testing.T) {
	s := session{host: "127.0.0.1:12345", path: "/test/"}
	post := func(path string) *httptest.ResponseRecorder {
		origin := "http://" + s.host
		r := httptest.NewRequest("POST", origin+s.path+path, strings.NewReader(`"flathub:org.kde.kate"`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := post("install"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	s.run = func(string, ...string) (string, error) { return "", errors.New("offline") }
	if w := post("catalog"); !strings.Contains(w.Body.String(), "offline") {
		t.Fatal(w.Body)
	}
	if w := post("install"); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
