package main

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSwitchFromRPM(t *testing.T) {
	for _, scenario := range []string{"success", "first user remote", "unverified new copy", "failed install", "stale original", "failed removal", "changed build"} {
		t.Run(scenario, func(t *testing.T) {
			h := inventoryHome(t)
			h.fedora = true
			h.has = func(name string) bool { return slices.Contains([]string{"pkexec", "rpm", "flatpak"}, name) }
			rpm := "qbittorrent\t1:5.0-1\tx86_64\t234\n"
			flat := ""
			userRemote := scenario != "first user remote"
			digest := strings.Repeat("a", 64)
			changes := []string{}
			h.run = func(cmd string, args ...string) (string, error) {
				switch cmd + " " + args[0] {
				case "rpm -qa":
					return rpm, nil
				case "rpm -e":
					if !slices.Equal(args, []string{"-e", "--test", "qbittorrent.x86_64"}) {
						t.Fatal(args)
					}
					return "", nil
				case "flatpak list":
					if args[1] == "--user" {
						return flat, nil
					}
					return "", nil
				case "flatpak remotes":
					if !userRemote && args[1] == "--user" {
						return "", nil
					}
					return "flathub https://dl.flathub.org/repo/", nil
				case "flatpak remote-add":
					if userRemote || args[1] != "--user" {
						t.Fatal(args)
					}
					changes = append(changes, "add remote")
					userRemote = true
					return "", nil
				case "flatpak remote-info":
					if !userRemote && args[1] != "--system" {
						t.Fatal(args)
					}
					return digest, nil
				case "flatpak install":
					if !slices.Equal(args, []string{"install", "--user", "--app", "--noninteractive", "flathub", "app/org.qbittorrent.qBittorrent/x86_64/stable"}) {
						t.Fatal(args)
					}
					changes = append(changes, "install")
					if scenario == "failed install" {
						return "", errors.New("offline")
					}
					if scenario != "unverified new copy" {
						flat = "org.qbittorrent.qBittorrent\tqBittorrent\t5.2\tx86_64\tstable\tflathub\t42 MB\t" + digest[:12]
					}
					return "", nil
				case "/usr/bin/pkexec /usr/bin/rpm":
					if !slices.Equal(args, []string{"/usr/bin/rpm", "-e", "qbittorrent.x86_64"}) || flat == "" {
						t.Fatal(args)
					}
					changes = append(changes, "remove")
					if scenario == "failed removal" {
						return "", errors.New("declined")
					}
					rpm = ""
					return "", nil
				}
				t.Fatal(cmd, args)
				return "", nil
			}
			a := h.installedApps().Items[0]
			plan, err := h.prepareCopy(copyRequest{Ref: a.Ref, Action: "switch-flatpak"})
			if err != nil || len(changes) != 0 {
				t.Fatal(err, changes)
			}
			if scenario == "stale original" {
				rpm = strings.Replace(rpm, "5.0", "5.2", 1)
			}
			if scenario == "changed build" {
				digest = strings.Repeat("b", 64)
			}
			_, err = plan.execute()
			if scenario == "first user remote" {
				if err != nil || !strings.Contains(strings.Join(plan.Steps, " "), "Подключить Flathub") || !slices.Equal(changes, []string{"add remote", "install", "remove"}) || rpm != "" {
					t.Fatal(err, changes, plan.Steps)
				}
			} else if scenario == "success" {
				if err != nil || !slices.Equal(changes, []string{"install", "remove"}) || rpm != "" {
					t.Fatal(err, changes)
				}
			} else if err == nil || rpm == "" || scenario != "failed removal" && slices.Contains(changes, "remove") {
				t.Fatal(err, changes)
			}
		})
	}
}

func TestRemovalScopeAndSettings(t *testing.T) {
	for _, scenario := range []string{"preserve", "trash", "duplicate", "failed uninstall", "symlink"} {
		t.Run(scenario, func(t *testing.T) {
			h := inventoryHome(t)
			h.has = func(cmd string) bool { return cmd == "gio" || cmd == "flatpak" }
			path := filepath.Join(h.home, ".var/app/org.example.App/config")
			if scenario == "symlink" {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), path); err != nil {
					t.Fatal(err)
				}
			}
			inventoryFile(t, filepath.Join(path, "settings"), "test")
			installed := true
			h.run = func(cmd string, args ...string) (string, error) {
				if cmd == "flatpak" && args[0] == "list" {
					if args[1] == "--user" && installed || args[1] == "--system" && scenario == "duplicate" {
						return "org.example.App\tExample\t1\tx86_64\tstable\tflathub\t42 MB\tabcdef123456", nil
					}
					return "", nil
				}
				if cmd == "flatpak" && slices.Equal(args, []string{"uninstall", "--user", "--app", "--noninteractive", "app/org.example.App/x86_64/stable"}) {
					if scenario != "failed uninstall" {
						installed = false
					}
					return "", nil
				}
				if cmd == "gio" && scenario == "trash" && !installed && slices.Equal(args, []string{"trash", "--", path}) {
					return "", os.Rename(path, path+"-trashed")
				}
				t.Fatal(cmd, args)
				return "", nil
			}
			a := h.installedApps().Items[0]
			req := copyRequest{Action: "remove", Ref: a.Ref, Trash: scenario != "preserve"}
			plan, e := h.prepareCopy(req)
			if scenario == "symlink" || scenario == "duplicate" {
				if e == nil {
					t.Fatal("shared/linked configuration eligible for removal")
				}
				req.Trash = false
				plan, e = h.prepareCopy(req)
			}
			if e != nil {
				t.Fatal(e)
			}
			_, e = plan.execute()
			if (e != nil) != (scenario == "failed uninstall") {
				t.Fatal(e)
			}
			if _, err := os.Stat(path); os.IsNotExist(err) != (scenario == "trash") {
				t.Fatal(err)
			}
			if scenario == "duplicate" && len(h.installedApps().Items) != 1 {
				t.Fatal("lost other scope")
			}
		})
	}
}

func TestRPMChangeExactVersion(t *testing.T) {
	for _, action := range []string{"reinstall", "update", "switch-rpm"} {
		h := inventoryHome(t)
		h.fedora = true
		c, err := sourcesFor(h)
		if err != nil {
			t.Fatal(err)
		}
		v, op := "1:5.2-1", "upgrade"
		if action == "reinstall" {
			v, op = "1:5.0-1", "reinstall"
		} else if action == "switch-rpm" {
			op = "install"
		}
		h.run = func(cmd string, args ...string) (string, error) {
			if cmd == "dnf5" {
				if !slices.Contains(args, "%{name}\t%{arch}\t%{evr}\n") || slices.Contains(args, "--latest-limit=1") == (action == "reinstall") {
					t.Fatal("wrong format or version filter", args)
				}
				if action == "reinstall" {
					return "qbittorrent\tx86_64\t1:5.2-1\nqbittorrent\tx86_64\t" + v, nil
				}
				return "qbittorrent\tx86_64\t" + v, nil
			}
			if cmd != "/usr/bin/pkexec" || !slices.Equal(args, []string{"/usr/bin/dnf5", "-y", op, "qbittorrent-" + v + ".x86_64"}) {
				t.Fatal(cmd, args)
			}
			return "", nil
		}
		a := installedCopy{Key: "rpm:qbittorrent", Source: "RPM", ID: "qbittorrent.x86_64", Version: "1:5.0-1"}
		plan, err := h.rpmChange(c, a, action, action == "switch-rpm")
		if err != nil {
			t.Fatal(err)
		}
		if e := plan.run(); e != nil {
			t.Fatal(e)
		}
		a.Version = v
		if !plan.matches(a) {
			t.Fatal(a)
		}
		a.ID = "qbittorrent.i686"
		if plan.matches(a) {
			t.Fatal("wrong arch")
		}
	}
}

func TestOneUseCopyPlan(t *testing.T) {
	s := session{host: "127.0.0.1:8080", path: "/test/"}
	count := 0
	makePlan := func() *copyPlan {
		return &copyPlan{Token: "reviewed", expires: time.Now().Add(time.Minute), execute: func() (string, error) { count++; return "ok", nil }}
	}
	post := func(token string) bool {
		req := httptest.NewRequest("POST", "http://"+s.host+s.path+"copy-apply", strings.NewReader(`{"token":"`+token+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+s.host)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		var result map[string]string
		if e := json.Unmarshal(w.Body.Bytes(), &result); e != nil {
			t.Fatal(e)
		}
		return result["status"] == "ok"
	}
	s.copyPlan = makePlan()
	if !post("reviewed") || post("reviewed") {
		t.Fatal("replay")
	}
	s.copyPlan = makePlan()
	if post("wrong") {
		t.Fatal("invalid")
	}
	s.copyPlan = makePlan()
	s.copyPlan.expires = time.Now().Add(-time.Second)
	if post("reviewed") || count != 1 {
		t.Fatal(count)
	}
}

func TestRPMCompanionRemoval(t *testing.T) {
	const base = "geany\tx86_64\t2.1-6.fc45\tgeany-2.1-6.fc45.src.rpm\n"
	const sibling = "geany-libgeany\tx86_64\t2.1-6.fc45\tgeany-2.1-6.fc45.src.rpm\n"
	a := installedCopy{ID: "geany.x86_64", Source: "RPM", Version: "2.1-6.fc45", native: true}
	for _, scenario := range []string{"paired", "unrelated", "external", "changed", "dependency", "not pinned"} {
		t.Run(scenario, func(t *testing.T) {
			removed, second := false, false
			h := target{run: func(cmd string, args ...string) (string, error) {
				if cmd == "/usr/bin/pkexec" {
					if !second || !slices.Equal(args, []string{"/usr/bin/rpm", "-e", "geany.x86_64", "geany-libgeany.x86_64"}) {
						t.Fatal(args)
					}
					removed = true
					return "", nil
				}
				if cmd != "rpm" {
					t.Fatal(cmd, args)
				}
				switch args[1] {
				case "--test":
					if len(args) == 3 && scenario == "changed" && second {
						return "", nil
					}
					if len(args) == 3 || scenario == "dependency" {
						return "", errors.New("needed by another package")
					}
					return "", nil
				case "--requires":
					if scenario == "not pinned" {
						return "geany-libgeany\n", nil
					}
					return "geany-libgeany = 2.1-6.fc45\n", nil
				case "--qf":
					return base, nil
				case "--whatrequires":
					if scenario == "external" {
						return strings.Replace(sibling, "geany-2.1", "other-2.1", 1), nil
					}
					if scenario == "unrelated" {
						return sibling + "another-app\tx86_64\t2.1-6.fc45\tgeany-2.1-6.fc45.src.rpm\n", nil
					}
					return sibling, nil
				}
				t.Fatal(args)
				return "", nil
			}}
			ids, err := h.rpmRemoval(a)
			if err == nil {
				second = true
				err = h.removeCopy(a, ids)
			}
			if (scenario == "paired") != removed || (scenario == "paired") != (err == nil) {
				t.Fatal(ids, err, removed)
			}
		})
	}
}
