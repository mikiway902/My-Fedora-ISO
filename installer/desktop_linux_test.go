package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserInstallation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "folder 100% $user"))
	d, err := newDesktop(false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	d.source = filepath.Join(dir, "build")
	if err = os.WriteFile(d.source, []byte("test exe"), 0755); err != nil {
		t.Fatal(err)
	}
	if d.installed || d.prefs.Check || d.prefs.Startup {
		t.Fatal("portable mode")
	}
	if err = d.install(); err != nil {
		t.Fatal(err)
	}
	if !d.installed || !d.prefs.ToTray || d.prefs.Startup || d.prefs.Auto {
		t.Fatal(d.prefs)
	}
	autostart := filepath.Join(dir, "config", "autostart", "my-fedora.desktop")
	if _, err = os.Stat(autostart); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err = d.configure(preferences{ToTray: true, Startup: true, Check: true, Hours: 12}); err != nil {
		t.Fatal(err)
	}
	entry, err := os.ReadFile(autostart)
	if err != nil || !strings.Contains(string(entry), `my-fedora" --background`) || !strings.Contains(string(entry), `100%% \\$user`) {
		t.Fatal(string(entry), err)
	}
	if err = d.configure(preferences{Hours: 24}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(autostart); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err = os.WriteFile(d.exe, []byte("different program"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = d.install(); err == nil {
		t.Fatal("overwrote unrelated file")
	}
	if _, err = desktopEntry("/tmp/a\nExec=invalid", true); err == nil {
		t.Fatal("invalid desktop entry")
	}
}
