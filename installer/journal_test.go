package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHistoryBoundedAndPrivate(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	old := historyEntry{At: time.Now().AddDate(0, 0, -31).Unix(), Title: "Expired"}
	if err := writeJSON(d.journalPath(), []historyEntry{old}); err != nil {
		t.Fatal(err)
	}
	d.record(installHistory(favoriteStep{Title: "Editor", Detail: "GitHub · https://private.test/?secret"}, "Проверено · 3.2", fmt.Errorf("private key")))
	data, err := os.ReadFile(d.journalPath())
	if err != nil || strings.Contains(string(data), "private") || strings.Contains(string(data), "Expired") || !strings.Contains(string(data), "GitHub") {
		t.Fatal(err, string(data))
	}
	events := make([]historyEntry, 520)
	for i := range events {
		events[i] = historyEntry{Title: fmt.Sprint(i), Action: "Обновление", Before: "1", After: "2", Outcome: "Готово"}
	}
	d.record(events...)
	items, err := d.history(time.Now())
	if err != nil || len(items) != 500 || items[0].Title != "20" || items[499].Title != "519" {
		t.Fatal(len(items), err)
	}
	if err = os.WriteFile(d.journalPath(), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	d.record(events[0])
	data, err = os.ReadFile(d.journalPath())
	if err != nil || string(data) != "broken" || d.journalError == "" {
		t.Fatal(err, d.journalError)
	}
}
func TestNoticeAndBusy(t *testing.T) {
	d := desktop{}
	p := processes{names: map[string]bool{}, flat: map[string]bool{"org.example.Test": true}}
	p.addExe("/opt/DeepSeek Harness/deepseek-harness")
	if !p.updating(component{id: "deepseek-harness"}) || p.updating(component{id: "harness"}) || !p.updating(component{manager: "flatpak", id: "org.example.Test/x86_64/stable"}) || !p.copyBusy(installedCopy{Source: "RPM", ID: "deepseek-harness.x86_64"}) {
		t.Fatal(p)
	}
	r := updateReport{Items: []component{{Title: "A", Key: "abc", Next: "2", manager: "direct"}}, Reboot: true}
	d.notifyReport(r)
	first := d.noticeID
	if first == "" || !strings.Contains(d.notice, "перезагрузку") {
		t.Fatal(d.notice)
	}
	d.noticeID = ""
	r.Generation = "scan-2"
	d.notifyReport(r)
	if d.noticeID != "" {
		t.Fatal("duplicate notice")
	}
	r.Items[0].Next = "3"
	d.notifyReport(r)
	if d.noticeID == first || d.noticeID == "" {
		t.Fatal("new version not reported")
	}
	called := false
	r.Items[0].custom = func() error { called = true; return nil }
	pick := map[string]component{"abc": r.Items[0]}
	r.applyChecked(nil, pick, false, func(component) error { return errAppRunning })
	if called || len(r.Deferred) != 1 || len(r.Errors) != 0 || len(r.Items) != 1 || r.events[0].Outcome != "Отложено" {
		t.Fatal(r)
	}
	r.Items[0].Next = "4"
	r.apply(nil, pick, false)
	if called || len(r.Errors) != 1 {
		t.Fatal("replayed changed update")
	}
}

func TestDNFRebootHint(t *testing.T) {
	for payload, want := range map[string]bool{
		`[{"type":"reboot","reboot_required":true,"packages":["glibc"]}]`: true,
		`[{"type":"service","reboot_required":true}]`:                     false,
		`[{"type":"reboot","reboot_required":false}]`:                     false,
		`[{"type":"reboot","reboot_required":"true"}]`:                    false,
		`null`: false, "error": false,
	} {
		if got := dnfRebootHint(payload); got != want {
			t.Fatal(payload, got)
		}
	}
}
func TestNoticeAfterClearAndVerifiedVersion(t *testing.T) {
	d := desktop{}
	r := updateReport{Reboot: true}
	d.notifyReport(r)
	id := d.noticeID
	d.notifyReport(updateReport{})
	if d.noticeID != "" || d.notice != "" {
		t.Fatal("stale notice", d.notice)
	}
	d.notifyReport(r)
	if d.noticeID == "" || d.noticeID == id {
		t.Fatal("second occurrence hidden")
	}
	step := favoriteStep{Title: "Editor", Detail: "APT · package"}
	for status, version := range map[string]string{
		"Проверено · 1:2.4-0": "1:2.4-0", "Проверено · /home/p": "", "Проверено · 3.4/secret": "",
		"Проверено · 1.0 secret": "", "Установлено в /home/p": "",
	} {
		if e := installHistory(step, status, nil); e.After != version || e.Source != "APT" {
			t.Fatal(e)
		}
	}
	if e := installHistory(step, "Проверено · 1.0", fmt.Errorf("failed")); e.After != "" {
		t.Fatal(e)
	}
}

func TestPackageProcessNames(t *testing.T) {
	for _, tc := range []struct{ manager, source, id, exe string }{
		{"aur", "Pacman", "localsend-bin", "localsend"},
		{"aur", "Pacman", "visual-studio-code-bin", "code"},
		{"apt", "APT", "localsend", "localsend_app"},
		{"pacman", "Pacman", "libreoffice", "soffice.bin"},
		{"scoop", "Scoop", "extras/vscode", "Code.EXE"},
		{"scoop", "Scoop", "extras/obs-studio", "obs64.exe"},
		{"scoop", "Scoop", "main/ripgrep", "rg.exe"},
		{"winget", "WinGet", "Telegram.TelegramDesktop", "Telegram.exe"},
		{"winget", "WinGet", "Microsoft.VisualStudioCode", "Code.exe"},
		{"winget", "WinGet", "BurntSushi.ripgrep.MSVC", "rg.exe"},
		{"direct", "AppImage", "LocalSend.AppImage", "localsend_app"},
	} {
		p := processes{names: map[string]bool{}}
		item := component{manager: tc.manager, id: tc.id}
		copy := installedCopy{ID: tc.id, Source: tc.source}
		p.addExe("prefix-" + tc.exe)
		p.addExe("extras")
		if p.updating(item) || p.copyBusy(copy) {
			t.Errorf("%s matched unrelated process", tc.id)
		}
		p.addExe(tc.exe)
		if !p.updating(item) || !p.copyBusy(copy) {
			t.Errorf("%s did not match %s", tc.id, tc.exe)
		}
	}
}
