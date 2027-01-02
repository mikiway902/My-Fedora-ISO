package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestWindowsShortcutBinding(t *testing.T) {
	const base = `C:\Program Files\Krita`
	const personalExe = `C:\Users\Tester\Krita\bin\krita.exe`
	const link = `C:\Users\Tester\Start Menu\Krita.lnk`
	both := []installedCopy{{Key: "k", Path: base}, {Key: "k", Path: `C:\Users\Tester\Krita`}}
	rows := []windowsRow{{Link: `C:\ProgramData\Programs\Krita.lnk`, Target: base + `\bin\krita.exe`}, {Link: link, Target: personalExe, User: true}}
	windowsLinks(both, rows)
	if both[0].Active || !both[1].Active || both[1].Launcher != link {
		t.Fatal(both)
	}
	before := both[1].fingerprint()
	rows[1].Target = `C:\Users\Tester\Krita\bin\other.exe`
	next := []installedCopy{{Key: "k", Path: both[1].Path}}
	windowsLinks(next, rows)
	if next[0].fingerprint() == before {
		t.Fatal("changed target ignored")
	}
	for _, exe := range []string{base + `Tools\program.exe`, base + `\..\program.exe`, base + `\unins001.exe`, base + `\shell.cmd`, `\\server\Krita\app.exe`} {
		a := []installedCopy{{Key: "k", Path: base}}
		windowsLinks(a, []windowsRow{{Link: link, Target: exe}})
		if a[0].Active {
			t.Fatal("unsafe link", exe)
		}
	}
	same := []installedCopy{{Key: "a", Path: base}, {Key: "b", Path: base + `\bin`}}
	windowsLinks(same, rows[:1])
	if same[0].Active || same[1].Active {
		t.Fatal("ambiguous roots")
	}
}
func TestWindowsCopyActions(t *testing.T) {
	for _, op := range []string{"update", "remove", "ambiguous", "other-scope", "truncated", "stale", "retargeted", "failed-removal"} {
		t.Run(op, func(t *testing.T) {
			h := inventoryHome(t)
			h.platform = "windows"
			h.has = func(s string) bool { return s == "winget" || s == "powershell.exe" }
			version, exe := "5.1", "krita.exe"
			var changes []string
			h.run = func(cmd string, args ...string) (string, error) {
				if cmd == "powershell.exe" {
					if args[len(args)-1] == windowsProcesses {
						return "explorer\r\n", nil
					}
					if args[len(args)-1] != listWindowsApps {
						t.Fatal("unexpected command")
					}
					if version == "" {
						return "[]", nil
					}
					return fmt.Sprintf(`[{"Title":"Krita","ID":"registered-app","Path":"C:\\Programs\\Krita","User":true,"Version":"%s"},{"Link":"C:\\Users\\Tester\\Programs\\Krita.lnk","Target":"C:\\Programs\\Krita\\%s","User":true}]`, version, exe), nil
				}
				if cmd != "winget" || !slices.Contains(args, "--scope") || !slices.Contains(args, "--source") {
					t.Fatal(cmd, args)
				}
				if args[0] == "list" {
					if slices.Contains(args, "machine") != (op == "other-scope") {
						return "", nil
					}
					if version == "" {
						return "", fmt.Errorf("0x8a150014")
					}
					row := "Krita KDE.Krita " + version + " 5.2 winget\n"
					if op == "ambiguous" {
						row += row
					}
					if op == "truncated" {
						row = strings.Replace(row, "KDE.Krita", "KDE.Krit…", 1)
					}
					return "Name ID Version Available Source\n------------------------\n" + row, nil
				}
				if !slices.Contains(args, "--exact") || !slices.Contains(args, "user") || !slices.Contains(args, "KDE.Krita") || !slices.Contains(args, "--version") || slices.Contains(args, "registered-app") {
					t.Fatal("unsafe action", args)
				}
				changes = append(changes, args[0])
				if args[0] == "upgrade" && slices.Contains(args, "5.2") {
					version = "5.2"
				}
				if args[0] == "uninstall" && slices.Contains(args, "5.1") && op != "failed-removal" {
					version = ""
				}
				return "", nil
			}
			inv := h.installedApps()
			if len(inv.Items) != 1 || !inv.Items[0].Active || len(inv.Errors) != 0 {
				t.Fatal(inv)
			}
			a := inv.Items[0]
			if op == "ambiguous" || op == "other-scope" || op == "truncated" {
				if len(a.Actions) > 0 || a.Source == "WinGet" {
					t.Fatal("unconfirmed copy", a)
				}
				return
			}
			if a.Source != "WinGet" || !slices.Contains(a.Actions, "remove") || !slices.Contains(a.Actions, "update") {
				t.Fatal(a)
			}
			action := op
			if action != "update" {
				action = "remove"
			}
			p, err := h.prepareCopy(copyRequest{Ref: a.Ref, Action: action})
			if err != nil || len(changes) != 0 {
				t.Fatal(err, changes)
			}
			if op == "stale" {
				version = "5.3"
			}
			if op == "retargeted" {
				exe = "other.exe"
			}
			_, err = p.execute()
			if op == "stale" || op == "retargeted" {
				if err == nil || len(changes) != 0 {
					t.Fatal("stale plan applied", err, changes)
				}
			} else if op == "failed-removal" {
				if err == nil {
					t.Fatal("unconfirmed removal")
				}
			} else if err != nil || len(changes) != 1 {
				t.Fatal(err, changes)
			}
		})
	}
}

func TestWingetInstallNeedsReadback(t *testing.T) {
	for _, row := range []string{"", "Other Example.Other 1.0 winget", "Editor Example.Editor 1.0 winget\nEditor Example.Editor 2.0 winget"} {
		installed := false
		_, err := install(extra{Winget: "Example.Editor"}, "windows", func(cmd string, args ...string) (string, error) {
			if cmd != "winget" || !slices.Contains(args, "--exact") || !slices.Contains(args, "Example.Editor") {
				t.Fatal(cmd, args)
			}
			if args[0] == "install" {
				installed = true
				return "", nil
			}
			if installed {
				return row, nil
			}
			return "", nil
		})
		if !installed || err == nil {
			t.Fatal("unconfirmed installation", row)
		}
	}
}
