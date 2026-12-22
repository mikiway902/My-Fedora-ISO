package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotRoundTrip(t *testing.T) {
	for _, test := range []struct{ key, initial, changed, field string }{
		{piKey, `[{"id":"pi.thinkrail","enabled":false,"settings":{"token":"old-secret"}},{"id":"unlisted","enabled":true}]`, `[{"id":"pi.thinkrail","enabled":true,"settings":{"token":"new-secret"}},{"id":"unlisted","enabled":false}]`, "pi.thinkrail"},
		{dshKey, `{"dependencies":{"dsh-better-sidebar":"1.0.0"},"dsh":{"profile":{"bundles":["core","dsh-better-sidebar"]}},"password":"old-secret"}`, `{"dependencies":{"dsh-better-sidebar":"1.0.0"},"dsh":{"profile":{"bundles":["core"]}},"password":"new-secret"}`, "dsh-better-sidebar"},
		{"rpm:code", `{"editor.fontSize":16,"claudeCode.preferredLocation":"sidebar","token":"old-secret","editor.insertSpaces":true}`, `{"editor.fontSize":12,"token":"new-secret","editor.insertSpaces":false}`, "editor.fontSize"},
		{discordKey, `{"IS_MAXIMIZED":true,"token":"old-secret"}`, `{"IS_MAXIMIZED":false,"token":"new-secret"}`, "IS_MAXIMIZED"},
	} {
		t.Run(test.key, func(t *testing.T) {
			h := inventoryHome(t)
			t.Setenv("DSH_HOME", "")
			t.Setenv("DISCORD_USER_DATA_DIR", "")
			p := h.profileFor(test.key, "")
			inventoryFile(t, p.path, test.initial)
			initial, _, e := p.capture()
			if e != nil {
				t.Fatal(e)
			}
			path, e := saveSnapshot(p.profile, initial)
			if e != nil || path == "" {
				t.Fatal(path, e)
			}
			disk, e := os.ReadFile(path)
			if e != nil || strings.Contains(string(disk), "secret") || strings.Contains(string(disk), "unlisted") || !strings.Contains(string(disk), test.field) {
				t.Fatal(string(disk), e)
			}
			st, _ := os.Stat(path)
			if st.Mode().Perm() != 0600 {
				t.Fatal(st.Mode())
			}
			snapshotsBefore := snapshots()
			if len(snapshotsBefore) != 1 {
				t.Fatal(snapshotsBefore)
			}
			id := snapshotsBefore[0].ID
			inventoryFile(t, p.path, test.changed)
			if e = p.restore(id, []byte(test.initial)); e == nil {
				t.Fatal("overwrote changed profile")
			}
			if e = p.restore(id, []byte(test.changed)); e != nil {
				t.Fatal(e)
			}
			changed, raw, e := p.capture()
			want, _ := json.Marshal(initial)
			got, _ := json.Marshal(changed)
			if e != nil || string(want) != string(got) || !strings.Contains(string(raw), "new-secret") || len(snapshots()) != 2 {
				t.Fatal(string(raw), e)
			}
			if e = os.WriteFile(path, append(disk, ' '), 0600); e != nil {
				t.Fatal(e)
			}
			if e = p.restore(id, raw); e == nil {
				t.Fatal("accepted modified snapshot")
			}
			if _, e := readSnapshot("../" + id); e == nil {
				t.Fatal("accepted path")
			}
		})
	}
}

func TestAutomaticSnapshot(t *testing.T) {
	h := inventoryHome(t)
	t.Setenv("DSH_HOME", "")
	p := h.profileFor(dshKey, "")
	item := component{Title: "DSH", Key: "release:appimage", manager: "direct", id: "deepseek-harness", Auto: true}
	calls := 0
	item.custom = func() error {
		calls++
		if len(snapshots()) != 1 {
			t.Fatal("installer ran before backup")
		}
		return nil
	}
	for _, raw := range []string{"{", `{"dependencies":{"dsh-better-sidebar":"1.1.0"},"dsh":{"profile":{"bundles":["core"]}}}`} {
		inventoryFile(t, p.path, raw)
		report := updateReport{Items: []component{item}}
		report.applyChecked(h.run, nil, true, h.backupBeforeUpdate())
		if raw == "{" && (calls != 0 || len(report.Errors) != 1 || len(report.Items) != 1) {
			t.Fatal(report)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestManualBackupAndRestore(t *testing.T) {
	h := inventoryHome(t)
	h.has = func(name string) bool { return name == "rpm" }
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd != "rpm" || args[0] != "-qa" {
			t.Fatal(cmd, args)
		}
		return "pi-desktop\t1.2.3-1\tx86_64\t512", nil
	}
	p := h.profileFor(piKey, "")
	inventoryFile(t, p.path, `[{"id":"pi.thinkrail","enabled":false}]`)
	a := h.installedApps().Items[0]
	plan, e := h.prepareCopy(copyRequest{Ref: a.Ref, Action: "backup"})
	if e != nil || len(snapshots()) != 0 {
		t.Fatal(e)
	}
	if _, e = plan.execute(); e != nil {
		t.Fatal(e)
	}
	id := snapshots()[0].ID
	inventoryFile(t, p.path, `[{"id":"pi.thinkrail","enabled":true}]`)
	plan, e = h.prepareCopy(copyRequest{Ref: a.Ref, Action: "restore", Snapshot: id})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = plan.execute(); e != nil {
		t.Fatal(e)
	}
	prefs, _, e := p.capture()
	if e != nil || prefs.Plugins["pi.thinkrail"] {
		t.Fatal(prefs, e)
	}
	if _, e = h.prepareCopy(copyRequest{Ref: a.Ref, Action: "remove"}); e == nil {
		t.Fatal("unsupported operation")
	}
	if filepath.Dir(backupDir()) != filepath.Join(h.home, ".config/my-fedora") {
		t.Fatal(backupDir())
	}
}
