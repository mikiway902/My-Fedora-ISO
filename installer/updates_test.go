package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUpdateScopes(t *testing.T) {
	installed := "org.example.App\tx86_64\tstable\tflathub\t1.0\tApp\norg.other.Bundle\tx86_64\tstable\tbundle-origin\t1\tOther\norg.example.Beta\tx86_64\tbeta\tflathub\t1\tBeta"
	updates := "org.example.App\tx86_64\tstable\t2.0\tApp\norg.other.Bundle\tx86_64\tstable\t2\tOther\norg.example.Beta\tx86_64\tbeta\t2\tBeta\norg.example.Absent\tx86_64\tstable\t1\tNew"
	var changed []string
	var flatChanged, rpmChanged bool
	run := func(name string, args ...string) (string, error) {
		switch name + " " + args[0] {
		case "flatpak remotes":
			return "flathub\thttps://dl.flathub.org/repo/\n", nil
		case "flatpak list":
			if flatChanged && args[1] == "--user" {
				return strings.Replace(installed, "1.0", "2.0", 1), nil
			}
			return installed, nil
		case "flatpak remote-ls":
			return updates, nil
		case "rpm -qa":
			if rpmChanged {
				return "git\t2\n", nil
			}
			return "git\t1\nrudesktop\t1\nunknown\t1\n", nil
		case "dnf5 -q":
			if !slices.Contains(args, "%{name}\t%{evr}\n") {
				t.Fatal("DNF5 must receive real separators", args)
			}
			return "git\t2\nrudesktop\t2\nunknown\t2\n", nil
		case "flatpak update", "/usr/bin/pkexec /usr/bin/dnf5":
			changed = append(changed, name+" "+strings.Join(args, " "))
			if name == "flatpak" {
				flatChanged = true
			} else {
				rpmChanged = true
			}
			return "", nil
		}
		t.Fatal(name, args)
		return "", nil
	}
	host := target{platform: "linux", fedora: true, run: run, has: func(string) bool { return true }}
	r := host.scan()
	if len(r.Items) != 3 || len(changed) > 0 || len(r.Errors) > 0 {
		t.Fatal(r, changed)
	}
	for _, request := range []updateRequest{{"wrong", []string{r.Items[0].Key}}, {r.Generation, nil}, {r.Generation, []string{"rpm:--help"}}, {r.Generation, []string{"rpm:git", "rpm:git"}}} {
		if _, err := r.selection(request); err == nil {
			t.Fatal(request)
		}
	}
	r.apply(run, nil, true)
	if len(changed) != 1 || changed[0] != "flatpak update --user --noninteractive app/org.example.App/x86_64/stable" || len(r.Items) != 2 {
		t.Fatal(changed, r)
	}
	flatChanged = false // restore the scan fixture for the manual case
	picked, err := r.selection(updateRequest{r.Generation, []string{"rpm:git"}})
	if err != nil {
		t.Fatal(err)
	}
	r = host.scan()
	r.apply(run, picked, false)
	if len(changed) != 2 || changed[1] != "/usr/bin/pkexec /usr/bin/dnf5 -y upgrade git" || len(r.Items) != 2 {
		t.Fatal(changed, r)
	}
	rpmChanged = false
	r = host.scan()
	r.Items[2].Next = "3"
	r.apply(run, picked, false)
	if len(changed) != 2 || len(r.Errors) != 1 {
		t.Fatal(r, changed)
	}
}

func TestUnexpectedDNFOutputIsNotNoUpdates(t *testing.T) {
	_, err := rpmUpdates(func(cmd string, args ...string) (string, error) {
		if cmd == "rpm" {
			return "7zip\t26.03-1.fc45\n", nil
		}
		return "7zip\\t26.06-1.fc45\n", nil
	})
	if err == nil {
		t.Fatal("silently dropped an upgrade")
	}
}

func TestUpdateWinGet(t *testing.T) {
	var changed []string
	run := func(name string, args ...string) (string, error) {
		if name != "winget" {
			t.Fatal(name)
		}
		if args[0] == "list" {
			return "Название ИД Версия Доступно\r\n-----------------------------\r\nVS Code Microsoft.VisualStudioCode 1.1 1.2 winget\r\nNo Name Vendor.Trunc… 1 2\r\nUnknown --help 1 2\r\n", nil
		}
		changed = append(changed, strings.Join(args, " "))
		return "", fmt.Errorf("installer failed")
	}
	host := target{platform: "windows", run: run, has: func(s string) bool { return s == "winget" }}
	r := host.scan()
	if len(r.Items) != 2 || len(changed) != 0 {
		t.Fatal(r)
	}
	r.apply(run, nil, true)
	if !slices.Equal(changed, []string{"upgrade --id Microsoft.VisualStudioCode --exact --source winget --scope user --version 1.2 --disable-interactivity --silent"}) || len(r.Items) != 2 || len(r.Errors) != 1 || len(r.Applied) != 0 {
		t.Fatal(r, changed)
	}
}

func TestUntrustedRemoteAndMissingManager(t *testing.T) {
	run := func(_ string, args ...string) (string, error) {
		if args[0] != "remotes" {
			t.Fatal("unverified source queried")
		}
		if args[1] == "--user" {
			return "flathub https://dl.flathub.org/repo/ no-gpg-verify", nil
		}
		return "", errors.New("offline")
	}
	host := target{platform: "linux", run: run, has: func(string) bool { return true }}
	r := host.scan()
	if len(r.Errors) != 2 || len(r.Items) > 0 {
		t.Fatal(r)
	}
	host.has = func(string) bool { return false }
	if len(host.scan().Errors) == 0 {
		t.Fatal("no manager reported as up to date")
	}
}

func TestScheduleDefaultsAndInterval(t *testing.T) {
	d := &desktop{prefs: preferences{Hours: 6}, installed: true, done: make(chan struct{}), wake: make(chan struct{}, 1)}
	s := &session{desktop: d}
	if d.due(time.Now()) {
		t.Fatal("must opt in")
	}
	d.prefs.Check = true
	now := time.Now()
	if !d.due(now) {
		t.Fatal("first check")
	}
	d.result.Checked = now.Unix()
	if d.due(now.Add(5*time.Hour)) || !d.due(now.Add(6*time.Hour)) {
		t.Fatal("interval")
	}
	d.running = "busy"
	if d.due(now.Add(8 * time.Hour)) {
		t.Fatal("overlap")
	}
	s.busy.Lock()
	if err := s.beginUpdates(false, updateRequest{}, true); err == nil {
		t.Fatal("parallel install")
	}
	s.busy.Unlock()
	for _, p := range []preferences{{Hours: 1}, {Hours: 12, Auto: true}, {Hours: 24, Startup: true}} {
		if p.validate() == nil {
			t.Fatal(p)
		}
	}
}
