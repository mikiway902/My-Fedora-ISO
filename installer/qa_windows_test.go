package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// Only in a new, offline Wine prefix inside the disposable Linux QA container.
// Never write to the startup list of the tester's Windows account.
func TestWineStartupSetting(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_WINE") != "registry" || os.Getenv("WINEPREFIX") != "/home/lab/my-fedora-lab" {
		t.Skip("requires disposable Wine")
	}
	if _, err := os.Stat(`Z:\run\.containerenv`); err != nil || smallText(`Z:\tmp\my-fedora-lab`) != "disposable\n" {
		t.Fatal("missing container marker")
	}
	const path = `Software\Microsoft\Windows\CurrentVersion\Run`
	read := func() (string, error) {
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
		if err != nil {
			return "", err
		}
		defer key.Close()
		value, _, err := key.GetStringValue("My Fedora")
		return value, err
	}
	if _, err := read(); err != registry.ErrNotExist {
		t.Fatal("start-up entry already exists or could not be inspected")
	}
	exe, err := installPath()
	if err != nil || !filepath.IsAbs(exe) || filepath.Base(exe) != "My Fedora.exe" {
		t.Fatal("user location", err)
	}
	d := desktop{dir: t.TempDir(), exe: exe, installed: true, prefs: preferences{Hours: 12}}
	pref := preferences{Hours: 12, ToTray: true, Startup: true}
	if err := d.configure(pref); err != nil {
		t.Fatal(err)
	}
	if got, err := read(); err != nil || got != `"`+exe+`" --background` {
		t.Fatal("start-up not registered", err)
	}
	pref.Startup = false
	if err := d.configure(pref); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err != registry.ErrNotExist {
		t.Fatal("start-up setting not cleared")
	}
}
