package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inventoryFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0755); err != nil {
		t.Fatal(err)
	}
}

func inventoryHome(t *testing.T) target {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))
	t.Setenv("XDG_DATA_DIRS", filepath.Join(home, "system"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	return target{home: home, platform: "linux", arch: "amd64", has: func(string) bool { return false }, run: func(name string, args ...string) (string, error) { t.Fatal(name, args); return "", nil }}
}

func TestInventoryIndependentManagers(t *testing.T) {
	h := inventoryHome(t)
	h.has = func(name string) bool { return name == "rpm" || name == "flatpak" }
	h.run = func(name string, args ...string) (string, error) {
		switch name + " " + args[0] {
		case "rpm -qa":
			return "qbittorrent\t1:5.2-1\tx86_64\t2048\nunknown-lib\t1\tnoarch\t12", nil
		case "flatpak list":
			if args[1] == "--system" {
				return "", errors.New("system unavailable")
			}
			return "org.qbittorrent.qBittorrent\tqBittorrent\t5.1\tx86_64\tstable\tflathub\t42 MB\norg.example.App\tExample\t\tx86_64\tmaster\tcustom\t4 MB", nil
		}
		t.Fatal(name, args)
		return "", nil
	}
	r := h.installedApps()
	if len(r.Errors) != 1 || len(r.Items) != 3 || r.Items[0].Key != r.Items[1].Key || r.Items[0].Size != "2.0 КиБ" || r.Items[1].Scope != personal || r.Items[2].Version != "" {
		t.Fatal(r)
	}
}

func TestDesktopPrecedenceAndAmbiguity(t *testing.T) {
	h := inventoryHome(t)
	p := filepath.Join(h.home, "Applications", "krita.AppImage")
	q := filepath.Join(h.home, ".local/bin", "krita-4.AppImage")
	inventoryFile(t, p, "dummy")
	inventoryFile(t, q, "dummy")
	link := func(path string) string {
		return "[Desktop Entry]\nExec=\"" + path + "\" %U\n[Desktop Action test]\nExec=/bin/false\n"
	}
	inventoryFile(t, filepath.Join(h.home, "system/applications/krita.desktop"), link(p))
	user := filepath.Join(h.dataHome(), "applications/krita.desktop")
	inventoryFile(t, user, link(q))
	r := h.installedApps()
	if len(r.Items) != 2 || r.Items[0].Key != r.Items[1].Key || r.Items[0].Active || !r.Items[1].Active || r.Items[1].Launcher != user {
		t.Fatal(r)
	}
	inventoryFile(t, user, "[Desktop Entry]\nHidden=true\nExec="+q)
	r = h.installedApps()
	if r.Items[0].Active || r.Items[1].Active {
		t.Fatal(r)
	}
	inventoryFile(t, user, link(q))
	inventoryFile(t, filepath.Join(h.dataHome(), "applications/other.desktop"), link(p))
	r = h.installedApps()
	if r.Items[0].Active || r.Items[1].Active || r.Items[0].Launcher == "" || r.Items[1].Launcher == "" {
		t.Fatal(r)
	}
}

func TestPIWrapperGuard(t *testing.T) {
	h := inventoryHome(t)
	dir := filepath.Join(h.home, ".local/opt/pi-desktop")
	image := filepath.Join(dir, "PI-Desktop.AppImage")
	app := filepath.Join(dir, "model-labels-1.2.3/AppRun")
	inventoryFile(t, image, "original")
	inventoryFile(t, app, "test")
	wrapper := filepath.Join(h.home, ".local/bin/pi-desktop")
	script := fmt.Sprintf(`#!/bin/sh
original="$HOME/.local/opt/pi-desktop/PI-Desktop.AppImage"
variant="$HOME/.local/opt/pi-desktop/model-labels-1.2.3"
if [ -x "$variant/AppRun" ] && printf '%%s  %%s\n' '%x' "$original" | sha256sum --status --check; then
    export APPIMAGE="$original" APPDIR="$variant"
    exec "$variant/AppRun" "$@"
fi
export APPIMAGE_EXTRACT_AND_RUN=1
exec "$original" "$@"
`, sha256.Sum256([]byte("original")))
	inventoryFile(t, wrapper, script)
	inventoryFile(t, filepath.Join(h.dataHome(), "applications/pi-desktop.desktop"), "[Desktop Entry]\nExec="+wrapper+" %U")
	r := h.installedApps()
	if len(r.Items) != 1 || r.Items[0].Path != app || !r.Items[0].Active {
		t.Fatal(r)
	}
	inventoryFile(t, image, "new release")
	r = h.installedApps()
	if !r.Items[0].Active || r.Items[0].Path != image {
		t.Fatal(r)
	}
	inventoryFile(t, wrapper, script+"# different wrapper\n")
	if h.installedApps().Items[0].Active {
		t.Fatal("unrecognized wrapper treated as active")
	}
}

func TestInventoryWindows(t *testing.T) {
	h := inventoryHome(t)
	h.platform = "windows"
	h.has = func(tool string) bool { return tool == "powershell.exe" }
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd != "powershell.exe" || args[len(args)-1] != listWindowsApps {
			t.Fatal(cmd, args)
		}
		return `[{"Title":"Editor","User":true,"Version":"1.0","KB":2048},{"Title":"Editor","User":false,"Version":"2.0"}]`, nil
	}
	r := h.installedApps()
	if len(r.Items) != 2 || r.Items[0].Key != r.Items[1].Key || r.Items[0].Scope != personal || r.Items[1].Scope != machine || r.Items[0].Size != "2.0 МиБ" {
		t.Fatal(r)
	}
}

func TestInventoryAccess(t *testing.T) {
	s := session{host: "127.0.0.1:8080", path: "/test/"}
	s.scanning.Store(true)
	for _, tc := range []struct {
		path, origin string
		code         int
	}{{"inventory", "https://example.org", 403}, {"inventory", "http://" + s.host, 409}, {"suggest", "http://" + s.host, 404}} {
		req := httptest.NewRequest("POST", "http://"+s.host+s.path+tc.path, strings.NewReader("null"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatal(w.Code)
		}
	}
}

func TestLauncherBindings(t *testing.T) {
	h := inventoryHome(t)
	dest := filepath.Join(h.home, "Applications", "localsend.AppImage")
	inventoryFile(t, dest, "custom")
	if err := saveReceipt("extra:localsend", "appimage", "present", artifact{Version: "1.18.1", SHA256: digest([]byte("custom"))}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(h.dataHome(), "applications", "my-fedora-localsend.desktop")
	command := "/usr/bin/env LANG=C GTK_THEME=\"Test Theme\" \"" + dest + "\" %U"
	for _, unsafe := range []string{"env PATH=/elsewhere " + dest, "env LD_PRELOAD=user " + dest, "sh -c " + dest, "env -S " + dest, "\"" + dest, "../" + dest} {
		if launchPath(unsafe) != "" {
			t.Fatalf("unexpected executable %s", unsafe)
		}
	}
	if launchPath(command) != dest {
		t.Fatal(command)
	}
	inventoryFile(t, link, "[Desktop Entry]\nExec="+command+"\n")
	inv := h.installedApps()
	if len(inv.Items) != 1 || !inv.Items[0].Active {
		t.Fatal(inv)
	}
	a := inv.Items[0]
	p, err := h.prepareCopy(copyRequest{Ref: a.Ref, Action: "remove"})
	if err != nil {
		t.Fatal(err)
	}
	inventoryFile(t, link, "[Desktop Entry]\nExec="+command+" --new\n")
	if _, err = p.execute(); err == nil || smallText(dest) != "custom" {
		t.Fatal("modified launcher accepted", err)
	}
}
