package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestSourceCatalog(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		c, err := sourcesFor(target{arch: arch})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]string{}
		safe := regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9.+_-]*$")
		for key, row := range c.Apps {
			if c.Titles[key] == "" {
				t.Fatal(key)
			}
			for src, id := range row {
				if sourceNames[src] == "" || !safe.MatchString(id) && !(src == "scoop" && (strings.HasPrefix(id, "main/") || strings.HasPrefix(id, "extras/")) && safe.MatchString(strings.SplitN(id, "/", 2)[1])) {
					t.Fatal(key, src, id)
				}
				if old := seen[src+":"+id]; old != "" {
					t.Fatal("duplicate", src, id, key, old)
				}
				seen[src+":"+id] = key
			}
		}
		for key, arches := range c.Pins {
			for src, p := range arches[arch] {
				if !strings.HasPrefix(p.URL, "https://github.com/") || len(p.SHA256) != 64 || p.Version == "" || c.Apps[key][src] == "" {
					t.Fatal(p)
				}
			}
		}
		for _, opt := range []sourcePrefs{{First: "--root"}, {Apps: map[string]choice{"rpm:qbittorrent": {First: "deb"}}}, {Apps: map[string]choice{"flathub:--help": {}}}} {
			if opt.validate(c) == nil {
				t.Fatal("unsafe choice", opt)
			}
		}
	}
}
func TestPriorities(t *testing.T) {
	for _, tc := range []struct {
		id     string
		atomic bool
		want   string
	}{{"ubuntu", false, "apt"}, {"debian", false, "apt"}, {"manjaro", false, "pacman"}, {"opensuse-tumbleweed", false, "zypper"}, {"debian", true, ""}, {"other", false, ""}} {
		if got := nativeManager("ID=\""+tc.id+"\"\n", tc.atomic); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, tc := range []struct {
		host target
		want string
	}{
		{target{platform: "linux", fedora: true}, "rpm flatpak appimage"},
		{target{platform: "linux", native: "apt"}, "apt deb flatpak appimage"},
		{target{platform: "linux", native: "pacman"}, "pacman flatpak aur appimage"},
		{target{platform: "linux"}, "flatpak appimage"},
		{target{platform: "windows"}, "winget exe msi scoop"},
	} {
		if strings.Join(tc.host.order(), " ") != tc.want {
			t.Fatal(tc)
		}
	}
	host := target{platform: "linux", fedora: true, arch: "arm64"}
	db, _ := sourcesFor(host)
	if db.Apps["extra:localsend"]["appimage"] != "" || db.Apps["extra:blender"]["flatpak"] != "" || db.Apps["extra:blender"]["rpm"] == "" {
		t.Fatal("wrong arch")
	}
}
func TestFallbackAndNoDuplicate(t *testing.T) {
	const id = "org.qbittorrent.qBittorrent"
	const key = "rpm:qbittorrent"
	for _, tc := range []struct {
		name                              string
		rpm, flat, strict, broken, prefer bool
		state, source                     string
	}{
		{"present", true, true, false, false, false, "ready", "DNF5"},
		{"absent", false, true, false, false, false, "ready", "Flathub"},
		{"strict", false, true, true, false, false, "manual", "пакет не найден"},
		{"failed", false, true, false, true, false, "manual", "signature"},
		{"preference", true, true, false, false, true, "ready", "Flathub"},
		{"none", false, false, false, false, false, "manual", "пакет не найден"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installed := ""
			changes := 0
			host := target{platform: "linux", arch: "amd64", home: t.TempDir(), fedora: true, has: func(string) bool { return true }, run: func(name string, args ...string) (string, error) {
				switch name + " " + args[0] {
				case "rpm -qa":
					return installed, nil
				case "flatpak list":
					return "", nil
				case "dnf5 -q":
					if tc.broken {
						return "", errors.New("signature error")
					}
					if tc.rpm {
						return "qbittorrent\n", nil
					}
					return "", nil
				case "flatpak remotes":
					return "flathub https://dl.flathub.org/repo/\n", nil
				case "flatpak remote-ls":
					if tc.strict || tc.broken {
						t.Fatal("forbidden fallback")
					}
					out := "org.example.Something\tstable\n"
					if tc.flat {
						out += id + "\tstable\n"
					}
					return out, nil
				default:
					changes++
					return "", errors.New("unexpected change")
				}
			}}
			pref := sourcePrefs{Apps: map[string]choice{key: {Strict: tc.strict}}}
			if tc.prefer {
				pref.First = "flatpak"
			}
			req := favoritesRequest{Selected: []string{key}}
			p, err := host.prepare(req, nil, nil, pref)
			if err != nil || len(p.Steps) != 1 || p.Steps[0].State != tc.state || !strings.Contains(p.Steps[0].Detail, tc.source) || changes != 0 {
				t.Fatal(p, err, changes)
			}
			if tc.state == "ready" {
				installed = "qbittorrent\t1.2\n"
				status, err := p.Steps[0].execute()
				if err != nil || !strings.Contains(status, "Уже установлено") || changes != 0 {
					t.Fatal(status, err)
				}
			}
		})
	}
}
func TestNativeInstallAndUpdate(t *testing.T) {
	for _, src := range []string{"apt", "pacman", "zypper"} {
		t.Run(src, func(t *testing.T) {
			installed := false
			var actions []string
			host := target{platform: "linux", arch: "amd64", native: src, home: t.TempDir(), has: func(cmd string) bool { return cmd != "flatpak" && cmd != "yay" && cmd != "paru" }, run: func(cmd string, args ...string) (string, error) {
				switch cmd {
				case "rpm", "dpkg-query":
					if installed {
						if cmd == "rpm" {
							return fmt.Sprintf("vlc\t%d\n", len(actions)), nil
						}
						return fmt.Sprintf("vlc\t%d\tinstalled\n", len(actions)), nil
					}
					return "", nil
				case "apt-cache":
					return "vlc:\n  Installed: (none)\n  Candidate: 1\n", nil
				case "apt":
					return "vlc/stable 2 amd64 [upgradable from: 1]\n", nil
				case "pacman":
					if args[0] == "-Slq" {
						return "vlc\n", nil
					}
					if args[0] == "-Qu" {
						return "vlc 1 -> 2\n", nil
					}
					if installed {
						return fmt.Sprintf("vlc %d\n", len(actions)), nil
					}
					return "", nil
				case "zypper":
					if slices.Contains(args, "list-updates") {
						return `<stream><update-status><update-list><update name="vlc" edition="2"/></update-list></update-status></stream>`, nil
					}
					return `<stream><search-result><solvable-list><solvable name="vlc" arch="x86_64"/></solvable-list></search-result></stream>`, nil
				case "/usr/bin/pkexec":
					actions = append(actions, strings.Join(args, " "))
					installed = true
					return "", nil
				}
				return "", fmt.Errorf("unexpected %s", cmd)
			}}
			plan, err := host.prepare(favoritesRequest{}, []string{"extra:vlc"}, nil, sourcePrefs{})
			if err != nil || len(plan.Steps) != 1 || plan.Steps[0].execute == nil || installed {
				t.Fatal(plan, err)
			}
			if _, err = plan.Steps[0].execute(); err != nil {
				t.Fatal(err)
			}
			report := host.scan()
			if len(report.Items) != 1 || report.Items[0].Next != "2" || report.Items[0].Auto {
				t.Fatal(report)
			}
			report.apply(host.run, nil, true)
			if len(actions) != 1 {
				t.Fatal(actions)
			}
			item := report.Items[0]
			report.apply(host.run, map[string]component{item.Key: item}, false)
			if len(report.Items) != 0 || len(report.Applied) != 1 || len(report.Errors) > 0 {
				t.Fatal(report)
			}
			if len(actions) != 2 || !strings.Contains(actions[1], "/usr/bin/"+src) || !strings.HasSuffix(actions[1], " vlc") {
				t.Fatal(actions)
			}
		})
	}
}
func TestSourceSettingsAndUpdates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	if err := writeJSON(sourcePath(), sourcePrefs{Apps: map[string]choice{"rpm:qbittorrent": {ManualUpdates: true}}}); err != nil {
		t.Fatal(err)
	}
	h := target{platform: "linux", arch: "amd64", home: dir, has: func(string) bool { return false }}
	r := updateReport{Items: []component{{Auto: true, manager: "flatpak", id: "org.qbittorrent.qBittorrent/x86_64/stable"}, {Auto: true, manager: "flatpak", id: "org.example.Other/x86_64/stable"}}}
	h.additionalScans(&r, func(string, []component, error) { t.Fatal("unexpected") })
	if r.Items[0].Auto || !r.Items[1].Auto {
		t.Fatal(r)
	}
	if !newerPin("1.10.1", "1.9.9") || newerPin("1.1.1", "2.1.0") || newerPin("1.0", "1.0") {
		t.Fatal("bad ordering")
	}
	if err := os.MkdirAll(filepath.Join(dir, "Applications"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Applications", "localsend.AppImage"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	h.has = func(string) bool { return false }
	c, _ := sourcesFor(h)
	if err := saveReceipt("extra:localsend", "appimage", "present", artifact{Version: "1.0.0", SHA256: "wrong"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.directUpdates(c, map[string]bool{}); err == nil {
		t.Fatal("must not replace changed appimage")
	}
}

func TestManagerErrorIsFinal(t *testing.T) {
	for _, problem := range []string{"signature invalid", "unsatisfied dependencies", "permission denied"} {
		calls := 0
		host := target{platform: "linux", native: "apt", arch: "amd64", home: t.TempDir(), has: func(string) bool { return true }, run: func(name string, args ...string) (string, error) {
			switch name {
			case "rpm", "dpkg-query":
				return "", nil
			case "flatpak":
				if args[0] == "list" {
					return "", nil
				}
			case "apt-cache":
				return "vlc:\n  Candidate: 2.0\n", nil
			case "/usr/bin/pkexec":
				calls++
				return "", errors.New(problem)
			}
			t.Fatalf("unreviewed manager %s %v", name, args)
			return "", nil
		}}
		p, err := host.prepare(favoritesRequest{}, []string{"extra:vlc"}, nil, sourcePrefs{})
		if err != nil || len(p.Steps) != 1 || p.Steps[0].execute == nil {
			t.Fatal(p, err)
		}
		if _, err = p.Steps[0].execute(); err == nil || err.Error() != problem || calls != 1 {
			t.Fatal(err, calls)
		}
	}
}

func TestStoreAndFavoriteShareSources(t *testing.T) {
	host := target{platform: "linux", arch: "amd64", fedora: true, home: t.TempDir(), has: func(name string) bool { return name == "rpm" }, run: func(name string, args ...string) (string, error) {
		if name != "rpm" {
			t.Fatal(name)
		}
		return "qbittorrent\t1.0", nil
	}}
	id := "org.qbittorrent.qBittorrent"
	store := map[string]extra{"flathub:" + id: {Flatpak: id}}
	p, err := host.prepare(favoritesRequest{}, []string{"flathub:" + id}, store, sourcePrefs{})
	if err != nil || p.Steps[0].State != "installed" || !strings.Contains(p.Steps[0].Detail, "RPM") {
		t.Fatal(p, err)
	}
	if _, err = host.prepare(favoritesRequest{}, []string{"flathub:unknown.ID"}, store, sourcePrefs{}); err == nil {
		t.Fatal("unreviewed id")
	}
}

func TestScoopWhenWinGetLacksPackage(t *testing.T) {
	installed := false
	h := target{platform: "windows", arch: "amd64", has: func(string) bool { return true }, run: func(cmd string, args ...string) (string, error) {
		if cmd == "winget" {
			switch args[0] {
			case "list":
				return "", nil
			case "show":
				return "", errors.New("0x8A150014")
			}
		}
		if cmd == "powershell.exe" {
			script := args[len(args)-1]
			switch {
			case strings.Contains(script, "scoop list"):
				if installed {
					return "extras/vlc 1\n", nil
				}
				return "", nil
			case strings.Contains(script, "scoop cat 'extras/vlc'"):
				return "found", nil
			case strings.Contains(script, "scoop install 'extras/vlc'"):
				installed = true
				return "", nil
			case strings.Contains(script, "scoop status"):
				return "vlc 1 2", nil
			}
		}
		t.Fatal(cmd, args)
		return "", nil
	}}
	p, err := h.prepare(favoritesRequest{}, []string{"extra:vlc"}, nil, sourcePrefs{})
	if err != nil || installed || len(p.Steps) != 1 || !strings.HasPrefix(p.Steps[0].Detail, "Scoop") {
		t.Fatal(p, err)
	}
	if _, err = p.Steps[0].execute(); err != nil || !installed {
		t.Fatal(err)
	}
	report := h.scan()
	if len(report.Items) != 1 || report.Items[0].manager != "scoop" || report.Items[0].Auto {
		t.Fatal(report)
	}
}
