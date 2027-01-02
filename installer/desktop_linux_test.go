package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDNFChildMask(t *testing.T) {
	cmd := exec.Command("/usr/bin/pkexec", "/usr/bin/dnf5", "-y", "install", "/tmp/a b.rpm")
	original := slices.Clone(cmd.Args)
	prepareCommand(cmd)
	if cmd.Path != "/usr/bin/sh" || !slices.Equal(cmd.Args[4:], original) {
		t.Fatal(cmd.Args)
	}
	// Replace the privileged command with a harmless child and inspect its mask.
	cmd.Args = append(cmd.Args[:4], "/usr/bin/sh", "-c", `umask; printf '%s' "$1"`, "test", "a b")
	if out, err := cmd.Output(); err != nil || string(out) != "0022\na b" {
		t.Fatal(string(out), err)
	}
	query := exec.Command("/usr/bin/dnf5", "repoquery")
	prepareCommand(query)
	if query.Path != "/usr/bin/dnf5" {
		t.Fatal("unprivileged command modified")
	}
}

func TestUpdateLaunchAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       string
	}{
		{"exit before UI", "exit 1", "завершилась"},
		{"wrong version", "printf 0.1.0 > ready-$2\nexec sleep 5", "номер версии"},
		{"ready", "printf 0.1.1 > ready-$2\nexec sleep 1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			d := desktop{dir: dir, exe: filepath.Join(dir, "my-fedora"), background: true}
			script := "#!/bin/sh\nset -eu\ncd \"$(dirname \"$0\")\"\ntest \"$1\" = --after-update\ntest \"$3\" = --background\n" + tc.body
			if err := os.WriteFile(d.exe, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			err := d.testLaunch("0.1.1")
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatal(err)
			}
			if markers, err := filepath.Glob(filepath.Join(dir, "ready-*")); err != nil || len(markers) > 0 {
				t.Fatal(markers, err)
			}
		})
	}
}

func TestSelfUpdatePreferenceMigration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	// A settings file from a version without a self-update preference.
	path := filepath.Join(dir, "my-fedora", "settings.json")
	if err := writeAtomic(path, []byte(`{"hours":24,"check":true,"auto":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := newDesktop(false)
	if err != nil {
		t.Fatal(err)
	}
	if !d.prefs.Self || !d.prefs.Check || d.prefs.Auto || d.prefs.Hours != 24 {
		t.Fatal(d.prefs)
	}
	d.close()
	if err := writeJSON(path, preferences{Hours: 6, Self: false}); err != nil {
		t.Fatal(err)
	}
	d, err = newDesktop(false)
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	if d.prefs.Self || d.prefs.Hours != 6 {
		t.Fatal("explicit opt-out lost", d.prefs)
	}
}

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

// Use an executable with a unique, temporary name so no user process can
// satisfy this check. A queued retry must obtain its command from a new scan.
func TestDeferredUpdateRunningProcess(t *testing.T) {
	h := inventoryHome(t)
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("requires sleep")
	}
	raw, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(h.home, fmt.Sprintf("my-fedora-busy-%d", os.Getpid()))
	if err = os.WriteFile(exe, raw, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "20")
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if live, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", cmd.Process.Pid)); err != nil || live != exe {
		t.Skip("executable is wrapped by the emulator or hidden")
	}
	item := component{Key: "reviewed", id: filepath.Base(exe), Title: "Editor", manager: "direct", Current: "1", Next: "2", custom: func() error { t.Fatal("stale command executed"); return nil }}
	d := &desktop{dir: h.home}
	s := session{desktop: d, run: h.run}
	r := updateReport{Items: []component{item}}
	s.applyUpdates(h, &r, map[string]component{item.Key: item}, false, nil)
	q, ok := d.waiting[item.Key]
	if len(r.Deferred) != 1 || len(r.Errors) != 0 || !ok || q.Item.custom != nil || !q.Expires.After(time.Now()) || s.pendingUpdates(time.Now()) {
		t.Fatal("not deferred", r, d.waiting)
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if activeProcesses(h).updating(item) {
		t.Fatal("already stopped")
	}
	calls := 0
	item.custom = func() error { calls++; return nil }
	for _, next := range []string{"3", "2"} {
		item.Next = next
		latest := updateReport{Items: []component{item}}
		s.applyUpdates(h, &latest, map[string]component{item.Key: q.Item}, false, d.waiting)
		if next == "3" && (len(latest.Errors) != 1 || calls != 0) || next == "2" && (len(latest.Applied) != 1 || calls != 1) {
			t.Fatal("stale or missed retry", latest, calls)
		}
	}
	if s.pendingUpdates(q.Expires) || len(d.waiting) != 0 {
		t.Fatal("expired item was retained")
	}
	q.Auto = true
	d.waiting[item.Key] = q
	if s.pendingUpdates(time.Now()) || len(d.waiting) != 0 {
		t.Fatal("automatic item retained after opting out")
	}
}
