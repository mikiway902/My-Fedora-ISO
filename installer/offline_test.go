package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineTransfers(t *testing.T) {
	const key = "extra:localsend"
	const id = "20270101-070000-deadbeef"
	for _, tc := range []string{"valid", "manifest", "hash", "wrong-arch", "link", "already", "changed-after-preview", "existing-file", "partial", "new-catalog"} {
		t.Run(tc, func(t *testing.T) {
			h := inventoryHome(t)
			c, err := sourcesFor(h)
			if err != nil {
				t.Fatal(err)
			}
			pin := c.Pins[key][h.arch]["appimage"]
			pin.SHA256 = digest([]byte("fixture"))
			c.Pins[key][h.arch]["appimage"] = pin
			init, err := h.offlinePlan(c, "", []string{key})
			if err != nil || init.Token == "" || init.execute == nil {
				t.Fatal(init, err)
			}
			if _, err := os.Stat(h.offlineRoot()); !os.IsNotExist(err) {
				t.Fatal("preview modified target")
			}
			dir := filepath.Join(h.offlineRoot(), id)
			file := filepath.Join(dir, "localsend.AppImage")
			manifest := filepath.Join(dir, "manifest.json")
			inventoryFile(t, file, "fixture")
			m, err := h.inspectSet(dir, c, []string{key})
			if err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "manifest":
				m.Files[0].File = "../outside"
			case "wrong-arch":
				m.Arch = "arm64"
			case "hash":
				inventoryFile(t, file, "tampered")
			case "new-catalog":
				pin.SHA256 = digest([]byte("new"))
				c.Pins[key][h.arch]["appimage"] = pin
			}
			if tc != "partial" {
				path := manifest
				if tc == "link" {
					path += ".other"
					if err = os.Symlink(path, manifest); err != nil {
						t.Skip(err)
					}
				}
				if err = writeJSON(path, m); err != nil {
					t.Fatal(err)
				}
			}
			dest := filepath.Join(h.home, "Applications", "localsend.AppImage")
			if tc == "already" {
				inventoryFile(t, dest, "custom")
			}
			p, err := h.offlinePlan(c, id, nil)
			switch tc {
			case "already":
				if err != nil || p.execute != nil || p.Token != "" || smallText(dest) != "custom" {
					t.Fatal(p, err)
				}
			case "valid", "changed-after-preview", "existing-file":
				if err != nil || p.execute == nil || p.Token == "" {
					t.Fatal(p, err)
				}
				if tc == "changed-after-preview" {
					inventoryFile(t, file, "tampered")
				}
				if tc == "existing-file" {
					inventoryFile(t, dest, "do not replace")
				}
				_, err = p.execute()
				if tc == "valid" {
					if err != nil || smallText(dest) != "fixture" {
						t.Fatal(err)
					}
					if _, err = managedReceipt(key, dest); err != nil {
						t.Fatal(err)
					}
				} else if err == nil || smallText(dest) == "fixture" {
					t.Fatal("unsafe apply", err)
				}
			default:
				if err == nil {
					t.Fatal("unsafe set", tc)
				}
			}
		})
	}
}
func TestOfflineRestrictions(t *testing.T) {
	h := inventoryHome(t)
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, keys := range [][]string{nil, {"rpm:bash"}, {"rpm:tree"}, {"extra:localsend", "extra:localsend"}, {"../junk"}, {"local:mathcad15"}} {
		if _, err = h.offlinePlan(c, "", keys); err == nil {
			t.Fatal(keys)
		}
	}
	if _, err = h.offlinePlan(c, "../", nil); err == nil {
		t.Fatal("unexpected id")
	}
	for _, arch := range []string{"386", "mips"} {
		h.arch = arch
		if len(h.offlineOptions(c)) > 0 {
			t.Fatal(arch)
		}
	}
	h.platform = "windows"
	h.arch = "amd64"
	if len(h.offlineOptions(c)) > 0 {
		t.Fatal("windows")
	}
	dir := t.TempDir()
	from, to := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
	inventoryFile(t, from, "changed")
	if verifiedFile(from, to, digest([]byte("expected"))) == nil {
		t.Fatal("checksum")
	}
	if _, err := os.Lstat(to); !os.IsNotExist(err) {
		t.Fatal("partial copy")
	}
	inventoryFile(t, to, "keep")
	if verifiedFile(from, to, digest([]byte("changed"))) == nil || smallText(to) != "keep" {
		t.Fatal("overwrite")
	}
}
func TestOfflineRPMRestrictions(t *testing.T) {
	h := inventoryHome(t)
	dir := t.TempDir()
	inventoryFile(t, filepath.Join(dir, "tree-1.x86_64.rpm"), "fake")
	const valid = "tree\t1.fc45\tx86_64\tFedora Project\tRSA, Key ID 655a4b02f577861e\n"
	for _, line := range []string{"", valid, strings.Replace(valid, "655a4b02f577861e", "unknown", 1), strings.Replace(valid, "x86_64", "aarch64", 1), strings.Replace(valid, "tree", "other", 1), strings.Replace(valid, "Fedora Project", "unknown", 1)} {
		h.run = func(cmd string, args ...string) (string, error) {
			switch cmd {
			case "rpmkeys":
				if !strings.Contains(strings.Join(args, " "), "_pkgverify_level signature") {
					t.Fatal(args)
				}
				if line == "" {
					return "", errors.New("bad signature")
				}
				return "", nil
			case "rpm":
				return line, nil
			default:
				t.Fatal(cmd)
			}
			return "", nil
		}
		_, err := h.inspectRPMs(dir, []string{"tree"})
		if (err == nil) != (line == valid) {
			t.Fatal(line, err)
		}
	}
}
