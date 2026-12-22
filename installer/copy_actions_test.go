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
	for _, scenario := range []string{"success", "unverified new copy", "failed install", "stale original", "failed removal", "changed build"} {
		t.Run(scenario, func(t *testing.T) {
			h := inventoryHome(t)
			h.fedora = true
			h.has = func(name string) bool { return slices.Contains([]string{"pkexec", "rpm", "flatpak"}, name) }
			rpm := "qbittorrent\t1:5.0-1\tx86_64\t234\n"
			flat := ""
			digest := strings.Repeat("a", 64)
			changes := []string{}
			h.run = func(cmd string, args ...string) (string, error) {
				switch cmd + " " + args[0] {
				case "rpm -qa":
					return rpm, nil
				case "flatpak list":
					if args[1] == "--user" {
						return flat, nil
					}
					return "", nil
				case "flatpak remotes":
					return "flathub https://dl.flathub.org/repo/", nil
				case "flatpak remote-info":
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
			if scenario == "success" {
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
