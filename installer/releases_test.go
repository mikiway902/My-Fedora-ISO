package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mockRelease(t *testing.T, key, arch, src, tag string) githubRelease {
	t.Helper()
	v := strings.TrimSuffix(strings.TrimPrefix(tag, "v"), "-arm64")
	name := releaseName(key, src, arch, v)
	if name == "" {
		t.Fatal(key, arch, src, tag)
	}
	raw := fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"state":"uploaded","digest":"sha256:%s","browser_download_url":"https://github.com/%s/releases/download/%s/%s"}]}`, tag, name, strings.Repeat("a", 64), releaseRepos[key], tag, name)
	var r githubRelease
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	return r
}
func TestReleaseIdentity(t *testing.T) {
	rows := []githubRelease{mockRelease(t, dshKey, "arm64", "ghrpm", "v0.3.0-rc.5-arm64"), mockRelease(t, dshKey, "amd64", "ghrpm", "v0.3.0-rc.3"), mockRelease(t, dshKey, "amd64", "ghrpm", "v0.3.0-rc.4")}
	pin, err := selectRelease(rows, dshKey, "amd64", "ghrpm")
	if err != nil || pin.Version != "0.3.0-rc.4" || !strings.HasSuffix(pin.URL, "deepseek-harness-0.3.0-rc.4-linux-x86_64-unsigned.rpm") {
		t.Fatal(pin, err)
	}
	if p, err := selectRelease(rows, dshKey, "arm64", "ghrpm"); err != nil || p.Version != "0.3.0-rc.5" {
		t.Fatal(p, err)
	}
	if !newerRelease("0.3.0-rc.10", "0.3.0~rc.9") || !newerRelease("0.3.0", "0.3.0-rc.4") || newerRelease("0.3.0-rc.4", "0.3.0") || newerRelease("../build", "0.3.0") {
		t.Fatal("version comparison")
	}
	if !packageMatches("deepseek-harness 0.3.0~rc.4 x86_64", "deepseek-harness", pin.Version, "x86_64") {
		t.Fatal(pin)
	}
	for _, bad := range []string{"other 0.3.0~rc.4 x86_64", "deepseek-harness 0.3.0~rc.4 aarch64", "deepseek-harness 0.3.0~rc.3 x86_64"} {
		if packageMatches(bad, "deepseek-harness", pin.Version, "x86_64") {
			t.Fatal(bad)
		}
	}
	rows[2].Assets[0].URL = "https://invalid.example/release.rpm"
	if _, err := selectRelease(rows, dshKey, "amd64", "ghrpm"); err == nil {
		t.Fatal("wrong origin")
	}
	rows[2] = mockRelease(t, dshKey, "amd64", "ghrpm", "v0.3.0-rc.4")
	rows[2].Assets[0].Digest = ""
	if _, err := selectRelease(rows, dshKey, "amd64", "ghrpm"); err == nil {
		t.Fatal("no hash")
	}
}
func TestReleasePermissions(t *testing.T) {
	h := target{platform: "linux", home: t.TempDir(), fedora: true, arch: "amd64"}
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, src, scope string
		consent, auto   bool
	}{
		{dshKey, "ghrpm", "--system", true, false}, {piKey, "ghdeb", "--system", true, false}, {happKey, "ghrpm", "--system", true, false},
		{dshKey, "appimage", "--user", false, false}, {dshKey, "appimage", "--user", true, true},
		{compassKey, "canary", "--system", true, false}, {compassKey, "canary", "--user", true, true},
	} {
		old, tag := "0.3.0-rc.3", "v0.3.0-rc.4"
		if tc.key == compassKey {
			old, tag = "20261217.2244", "v20261219.0031"
		} else if tc.key != dshKey {
			old, tag = "1.0.0", "1.0.1"
		}
		cache := releaseCache{tc.key: {mockRelease(t, tc.key, h.arch, tc.src, tag)}}
		item, err := h.releaseItem(cache, c, tc.key, tc.src, tc.scope, old, choice{VendorAuto: tc.consent}, receipt{})
		if err != nil || item.Key == "" || item.Auto != tc.auto || item.custom == nil {
			t.Fatal(tc, item, err)
		}
		if tc.src == "appimage" && item.custom() == nil {
			t.Fatal("must not replace an unknown AppImage")
		}
	}
}
func TestLegacyFavoritesAndDiscord(t *testing.T) {
	h := target{platform: "linux", home: t.TempDir(), fedora: true, arch: "amd64", has: func(string) bool { return false }}
	c, _ := sourcesFor(h)
	if got := strings.Join(h.choices(c.Apps[dshKey], sourcePrefs{}, dshKey), " "); got != "ghrpm appimage" {
		t.Fatal(got)
	}
	if got := strings.Join(h.choices(c.Apps[discordKey], sourcePrefs{}, discordKey), " "); got != "discord flatpak" {
		t.Fatal(got)
	}
	var cat favoriteCatalog
	if err := json.Unmarshal(catalog, &cat); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{dshKey, compassKey, discordKey} {
		for _, legacy := range []bool{false, true} {
			req := favoritesRequest{Presets: presetSelection(cat, k)}
			if legacy {
				req.Manual = []string{k}
			} else {
				req.Selected = []string{k}
			}
			if _, err := cat.validate(req); err != nil {
				t.Fatal(k, err)
			}
		}
	}
	if err := writeAtomic(filepath.Join(h.discordDir(), "discord"), []byte("existing"), 0755); err != nil {
		t.Fatal(err)
	}
	p, err := h.plan(favoritesRequest{Selected: []string{discordKey}})
	if err != nil || len(p.Steps) != 1 || p.Steps[0].State != "installed" {
		t.Fatal(p, err)
	}
	if _, err := h.installDiscord(true, "1.0.2"); err == nil {
		t.Fatal("unknown launcher")
	}
}
func TestDiscordArchive(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "archive")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"discord", "discord.png", "launcher.conf", "updater_bootstrap", "postinst.sh", "../outside"} {
		if err := tw.WriteHeader(&tar.Header{Name: "Discord/" + name, Size: 1, Mode: 0777}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte("x"))
	}
	tw.Close()
	gz.Close()
	f.Close()
	out := filepath.Join(dir, "extracted")
	os.Mkdir(out, 0700)
	if err = extractDiscord(file, out); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"extracted/postinst.sh", "outside"} {
		if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Fatal(path)
		}
	}
}
