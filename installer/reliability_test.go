package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPlanIsolatesInventoryFailure(t *testing.T) {
	for _, failAt := range []int{1, 2} {
		t.Run([]string{"", "planning", "execution"}[failAt], func(t *testing.T) {
			reads, changes := 0, 0
			h := target{platform: "linux", arch: "amd64", home: t.TempDir(), fedora: true, has: func(cmd string) bool { return cmd == "rpm" || cmd == "pkexec" || cmd == "flatpak" }}
			h.run = func(cmd string, args ...string) (string, error) {
				switch cmd {
				case "rpm":
					if changes > 0 {
						return "git\n", nil
					}
					return "", nil
				case "flatpak":
					if args[0] != "list" {
						t.Fatal("unexpected fallback", args)
					}
					reads++
					if reads >= failAt {
						return "", errors.New("flatpak database unavailable")
					}
					return "", nil
				case "dnf5":
					return "git\nqbittorrent\n", nil
				case "/usr/bin/pkexec":
					if len(args) != 5 || args[4] != "git" {
						t.Fatal("duplicate risk", args)
					}
					changes++
					return "", nil
				}
				t.Fatal(cmd, args)
				return "", nil
			}
			req := favoritesRequest{Selected: []string{"rpm:git", "rpm:qbittorrent"}}
			if failAt == 1 {
				req.Selected = append(req.Selected, "flatpak:org.chromium.Chromium", "flatpak:cz.viceverse.serein")
			}
			p, err := h.plan(req)
			if err != nil || len(p.Steps) == 0 || p.Steps[0].execute == nil || reads != 1 || changes != 0 {
				t.Fatal(p, err, reads)
			}
			if failAt == 1 {
				if len(p.Steps) != 4 || strings.Contains(p.Steps[0].Detail, "qbittorrent") {
					t.Fatal(p.Steps)
				}
				for _, step := range p.Steps[1:] {
					if step.execute != nil || !strings.Contains(step.Detail, "database unavailable") {
						t.Fatal(step)
					}
				}
			}
			_, err = p.Steps[0].execute()
			if changes != 1 || failAt == 1 && err != nil || failAt == 2 && (err == nil || !strings.Contains(err.Error(), "database unavailable")) {
				t.Fatal(changes, err)
			}
		})
	}
}

func TestPlanRecognizesOtherCopyOnRPMFailure(t *testing.T) {
	h := target{platform: "linux", arch: "amd64", home: t.TempDir(), fedora: true, has: func(cmd string) bool { return cmd == "rpm" || cmd == "flatpak" }, run: func(cmd string, args ...string) (string, error) {
		if cmd == "rpm" {
			return "", errors.New("RPM unavailable")
		}
		if cmd == "flatpak" && args[0] == "list" {
			return "org.qbittorrent.qBittorrent\n", nil
		}
		t.Fatal(cmd, args)
		return "", nil
	}}
	p, err := h.plan(favoritesRequest{Selected: []string{"rpm:git", "rpm:qbittorrent"}})
	if err != nil || len(p.Steps) != 2 || p.Steps[0].State != "manual" || p.Steps[1].State != "installed" {
		t.Fatal(p, err)
	}
}

func TestVerifyIndividualRPMs(t *testing.T) {
	var items []component
	selected := map[string]component{}
	for _, id := range []string{"git", "jq", "tree"} {
		item := component{Key: "rpm:" + id, Title: id, Current: "1", Next: "2:2-1", id: id, manager: "rpm"}
		items = append(items, item)
		selected[item.Key] = item
	}
	reads := 0
	report := updateReport{Items: items}
	report.apply(func(cmd string, args ...string) (string, error) {
		if cmd == "/usr/bin/pkexec" {
			return "", nil
		}
		if cmd != "rpm" || !strings.Contains(args[len(args)-1], "%{EVR}") {
			t.Fatal(cmd, args)
		}
		reads++
		return "git\t2:2-1\njq\t1\n", nil
	}, selected, false)
	if reads != 1 || !slices.Equal(report.Applied, []string{"git"}) || len(report.Items) != 2 || len(report.Errors) != 2 {
		t.Fatal(report, reads)
	}
}

func TestVerifyFlatpakBuildAndScope(t *testing.T) {
	const id = "org.example.App/x86_64/stable"
	for _, tc := range []struct {
		name, current, next, got, build, active string
		success                                 bool
	}{
		{"same version rebuild", "2", "2", "2", "abcdef123456", "abcdef123456", true},
		{"old build", "2", "2", "2", "abcdef123456", "111111111111", false},
		{"old version", "1", "2", "1", "", "", false},
		{"no evidence", "", "", "", "", "", false},
		{"verified version", "1", "2", "2", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := component{Key: "flatpak:user", Title: "App", Current: tc.current, Next: tc.next, Build: tc.build, manager: "flatpak", scope: "--user", id: id, Auto: true}
			report := updateReport{Items: []component{item}}
			report.apply(func(cmd string, args ...string) (string, error) {
				if cmd != "flatpak" || args[1] != "--user" {
					t.Fatal(cmd, args)
				}
				if args[0] == "update" {
					return "", nil
				}
				if args[0] != "list" {
					t.Fatal(args)
				}
				return "org.example.App\tx86_64\tstable\tflathub\t" + tc.got + "\tApp\t" + tc.active, nil
			}, nil, true)
			if (len(report.Applied) == 1) != tc.success || (len(report.Items) == 0) != tc.success || (len(report.Errors) == 0) != tc.success {
				t.Fatal(report)
			}
		})
	}
}

func TestVerifyWinGetReadback(t *testing.T) {
	item := component{manager: "winget", scope: "user", id: "Example.App", Title: "App", Next: "2", Current: "1", Auto: true}
	for _, line := range []string{"App Example.App 2 winget", "App Example.App 1 2 winget", "App Example.App.Tools 2 winget", ""} {
		report := updateReport{Items: []component{item}}
		report.apply(func(cmd string, args ...string) (string, error) {
			if cmd != "winget" || !slices.Contains(args, "--exact") || !slices.Contains(args, "user") || !slices.Contains(args, item.id) {
				t.Fatal(cmd, args)
			}
			if args[0] == "upgrade" {
				return "", nil
			}
			if line == "" {
				return "", errors.New("read error")
			}
			return line, nil
		}, nil, true)
		if (len(report.Applied) == 1) != (line == "App Example.App 2 winget") {
			t.Fatal(report)
		}
	}
}

func TestFlatpakOfferWithoutDisplayVersion(t *testing.T) {
	const app = "org.example.App\tx86_64\tstable\t"
	const active = "ce33a86c3255"
	offered := "82614efad294"
	run := func(cmd string, args ...string) (string, error) {
		if cmd != "flatpak" || args[1] != "--user" {
			t.Fatal(cmd, args)
		}
		switch args[0] {
		case "remotes":
			return "flathub\thttps://dl.flathub.org/repo/\n", nil
		case "list":
			return app + "flathub\t1.0\tApp\t" + active, nil
		case "remote-ls":
			return app + "\tApp\t" + offered, nil
		}
		t.Fatal(args)
		return "", nil
	}
	items, err := flatpakUpdates(run, "--user")
	if err != nil || len(items) != 1 || items[0].Build != offered || items[0].Next != "" {
		t.Fatal(items, err)
	}
	selected := map[string]component{items[0].Key: items[0]}
	offered = "abcdef123456"
	items, err = flatpakUpdates(run, "--user")
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	report := updateReport{Items: items}
	report.apply(run, selected, false)
	if len(report.Errors) != 1 || len(report.Applied) != 0 || len(report.Items) != 1 {
		t.Fatal(report)
	}
	offered = active
	if items, err := flatpakUpdates(run, "--user"); err != nil || len(items) != 0 {
		t.Fatal(items, err)
	}
}

func TestDirectVersionMatches(t *testing.T) {
	for _, tc := range []struct {
		source, installed string
		want              bool
	}{
		{"msi", "2.8.0.0", true}, {"exe", "2.8.0", true}, {"msi", "2.8.0.1", false},
		{"deb", "2.8.0+66-1", true}, {"deb", "2.8.0-1", true}, {"deb", "2.8.0~rc.1", false},
		{"deb", "2.8.1", false}, {"exe", "present", false}, {"msi", "", false},
	} {
		if directVersionMatches(tc.source, tc.installed, "2.8.0") != tc.want {
			t.Fatal(tc)
		}
	}
}
