package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestEmbeddedCatalog(t *testing.T) {
	html, err := render()
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := bytes.Cut(html, []byte("const catalog = "))
	if !ok {
		t.Fatal("missing catalog")
	}
	var data json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(rest)).Decode(&data); err != nil {
		t.Fatal(err)
	}
	var want bytes.Buffer
	json.HTMLEscape(&want, catalog)
	if !bytes.Equal(data, bytes.TrimSpace(want.Bytes())) {
		t.Fatal("portable catalog differs from GTK catalog")
	}
}

func TestFlatpak(t *testing.T) {
	apps, err := extraApps()
	if err != nil {
		t.Fatal(err)
	}
	app := apps["extra:pdfarranger"]
	var calls []string
	var installed, remote bool
	run := func(name string, args ...string) (string, error) {
		if name != "flatpak" {
			t.Fatal(name)
		}
		calls = append(calls, args[0])
		switch args[0] {
		case "list":
			if installed {
				return app.Flatpak + "\n", nil
			}
		case "remotes":
			if remote {
				return "flathub\thttps://dl.flathub.org/repo/\n", nil
			}
		case "remote-add":
			remote = true
		case "install":
			want := []string{"install", "--user", "--app", "--noninteractive", "flathub", "com.github.jeromerobert.pdfarranger//stable"}
			if !reflect.DeepEqual(args, want) {
				t.Fatal(args)
			}
			installed = true
		default:
			t.Fatal(args)
		}
		return "", nil
	}
	for _, want := range []string{"Установлено", "Уже установлено"} {
		got, err := install(app, "linux", run)
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	if strings.Join(calls, " ") != "list remotes remote-add remotes install list list" {
		t.Fatal(calls)
	}
	for _, line := range []string{"flathub\thttps://invalid.example/repo/", "flathub\thttps://dl.flathub.org/repo/\tno-gpg-verify"} {
		if _, err := flathubRemote(func(string, ...string) (string, error) { return line, nil }, "--user"); err == nil {
			t.Fatal(line)
		}
	}
}

func TestWinget(t *testing.T) {
	apps, _ := extraApps()
	var invoked bool
	_, err := install(apps["extra:freecad"], "windows", func(name string, args ...string) (string, error) {
		if name != "winget" {
			t.Fatal(name)
		}
		if args[0] == "list" {
			if invoked {
				return "FreeCAD FreeCAD.FreeCAD 1.0.2 winget", nil
			}
			return "", nil
		}
		want := []string{"install", "--id", "FreeCAD.FreeCAD", "--exact", "--source", "winget", "--no-upgrade", "--disable-interactivity"}
		if !reflect.DeepEqual(args, want) {
			t.Fatal(args)
		}
		invoked = true
		return "", nil
	})
	if !invoked || err != nil {
		t.Fatal(err)
	}
}

func TestDirectInstallRequiresReviewedPlan(t *testing.T) {
	calls := 0
	s := session{host: "127.0.0.1:12345", path: "/session/",
		run: func(name string, args ...string) (string, error) {
			calls++
			return "org.freecad.FreeCAD FreeCAD.FreeCAD", nil
		}}
	origin := "http://" + s.host
	for _, c := range []struct {
		path, origin, body string
		status             int
	}{
		{"/session/install", origin, `"rpm:code"`, 400},
		{"/session/install", origin, `"extra:unknown"`, 400},
		{"/session/install", origin, `{"id":"extra:freecad"}`, 400},
		{"/wrong/install", origin, `"extra:freecad"`, 404},
		{"/session/install", "https://example.com", `"extra:freecad"`, 403},
		{"/session/install", origin, `"extra:freecad"`, 400},
	} {
		req := httptest.NewRequest("POST", origin+c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", c.origin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != c.status {
			t.Fatalf("%v got %d", c, w.Code)
		}
	}
	if calls != 0 {
		t.Fatal(calls)
	}
}
