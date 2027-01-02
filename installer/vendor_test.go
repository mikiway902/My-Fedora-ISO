package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVendorSelection(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", "386"} {
		for _, manager := range []string{"rpm", "apt", "", "pacman"} {
			h := inventoryHome(t)
			h.arch = arch
			h.fedora = manager == "rpm"
			h.native = manager
			src, a := h.ruPackage()
			if arch == "386" || manager == "" || manager == "pacman" {
				if src != "" || a.URL != "" {
					t.Fatal(arch, manager, a)
				}
				continue
			}
			if !strings.HasPrefix(a.URL, "https://rudesktop.ru/download/rudesktop-"+a.Version+"-") || !backupID.MatchString(a.SHA256) {
				t.Fatal(a)
			}
			if manager == "rpm" && src != "ghrpm" || manager == "apt" && src != "ghdeb" {
				t.Fatal(manager, src)
			}
		}
	}
	h := inventoryHome(t)
	h.fedora = true
	h.has = func(string) bool { return true }
	current := "3.1.280-0"
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd == "rpm" && args[0] == "-qa" {
			return "rudesktop\t" + current + "\n", nil
		}
		if cmd == "rpm" && args[0] == "-ql" {
			return "/usr/bin/rudesktop\n", nil
		}
		t.Fatal(cmd, args)
		return "", nil
	}
	rows, err := h.ruUpdate()
	if err != nil || len(rows) != 1 || rows[0].Auto || rows[0].Current != "3.1.280" {
		t.Fatal(rows, err)
	}
	current = "3.1.589-0"
	if err := rows[0].custom(); err == nil {
		t.Fatal("old offer still valid")
	}
	rows, err = h.ruUpdate()
	if err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
func TestExtensionCompatibility(t *testing.T) {
	h := inventoryHome(t)
	h.gnome = true
	h.has = func(s string) bool { return s == "gnome-shell" }
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd != "gnome-shell" || args[0] != "--version" {
			t.Fatal(cmd, args)
		}
		return "GNOME Shell 51.2\n", nil
	}
	const audio = "quick-settings-audio-panel@rayzeq.github.io"
	const buzz = "ResourceBuzzLite@hridoybuzz.dev"
	plan := favoritePlan{}
	h.planExtension(&plan, "panel", audio)
	h.planExtension(&plan, "buzz", buzz)
	if plan.Steps[0].execute == nil || plan.Steps[1].execute != nil || !strings.Contains(plan.Steps[1].Detail, "51") {
		t.Fatal(plan.Steps)
	}
	meta := `{"shell-version":["51"],"uuid":"` + audio + `","version":108}`
	if checkGnomeMeta([]byte(meta), audio, "51", "108") != nil || checkGnomeMeta([]byte(meta), buzz, "51", "108") == nil || checkGnomeMeta([]byte(meta), audio, "51", "109") == nil {
		t.Fatal(meta)
	}
	root := filepath.Join(h.dataHome(), "gnome-shell/extensions", audio)
	inventoryFile(t, filepath.Join(root, "metadata.json"), meta)
	inventoryFile(t, filepath.Join(root, "settings"), "personal")
	if _, err := plan.Steps[0].execute(); err == nil {
		t.Fatal("overwrite")
	}
	h.planExtension(&plan, "panel", audio)
	if plan.Steps[2].State != "installed" || smallText(filepath.Join(root, "settings")) != "personal" {
		t.Fatal(plan.Steps)
	}
}

// Optional offline QA against unmodified files from the vendor sites.
func TestVendorArchives(t *testing.T) {
	dir := os.Getenv("MY_FEDORA_QA_FIXTURES")
	if !filepath.IsAbs(dir) {
		t.Skip("set MY_FEDORA_QA_FIXTURES to the vendor download directory")
	}
	for id, a := range extensionPins {
		file := filepath.Join(dir, id+".zip")
		if hash, err := fileDigest(file); err != nil || hash != a.SHA256 {
			t.Fatal(id, err, hash)
		}
		major := "51"
		if a.Version == "3" {
			major = "50"
		}
		if err := verifyExtensionZip(file, id, major, a); err != nil {
			t.Fatal(id, err)
		}
	}
	for _, manager := range []string{"rpm", "apt"} {
		for _, arch := range []string{"amd64", "arm64"} {
			h := target{platform: "linux", native: manager, arch: arch}
			_, a := h.ruPackage()
			if hash, err := fileDigest(filepath.Join(dir, filepath.Base(a.URL))); err != nil || hash != a.SHA256 {
				t.Fatal(a, hash, err)
			}
		}
	}
}

func TestLocalAsconStatus(t *testing.T) {
	base := map[string]string{kompasStudy: "25.0.8-0", polynomLibrary: "24.0-0"}
	for _, name := range []string{kompasStudy, polynomLibrary} {
		if msg, ok := asconStatus(name, base); ok || msg == "" {
			t.Fatal(name, msg)
		}
	}
	base["ascon-kompas-graphic-v25"] = "25.0.7-0"
	if _, ok := asconStatus(kompasStudy, base); ok {
		t.Fatal("mismatched graphics package")
	}
	base["ascon-kompas-graphic-v25"] = base[kompasStudy]
	base["ascon-commons-24.0"] = "24.0-0"
	for _, name := range []string{kompasStudy, polynomLibrary} {
		if msg, ok := asconStatus(name, base); !ok || !strings.Contains(msg, "проверьте") {
			t.Fatal(name, msg)
		}
	}
}
func TestDEBPreflightRejectsUnrelatedRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example.deb")
	for _, line := range []string{"Remv libappindicator3-1 [1.0]", "  Purg previous-app [2.0]", "Inst example [1.0] (2.0 local-deb)"} {
		run := func(name string, args ...string) (string, error) {
			if name != "apt-get" || strings.Join(args, " ") != "--simulate install "+path {
				t.Fatal(name, args)
			}
			return "Reading package lists...\n" + line + "\n", nil
		}
		if err := debPreflight(run, path); (err == nil) != strings.HasPrefix(line, "Inst") {
			t.Fatal(line, err)
		}
	}
	if err := debPreflight(nil, "./local.deb"); err == nil {
		t.Fatal("relative DEB path")
	}
}
