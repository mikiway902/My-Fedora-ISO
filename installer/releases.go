package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	dshKey     = "rpm:deepseek-harness"
	piKey      = "rpm:pi-desktop"
	happKey    = "rpm:happ"
	compassID  = "io.github.Compass_Browser.Compass"
	compassKey = "flatpak:" + compassID
	discordKey = "local:discord"
)

var releaseRepos = map[string]string{
	dshKey:     "butterpurse-dot/deepseek-harness-linux",
	piKey:      "vastsa/PI-Desktop",
	happKey:    "Happ-proxy/happ-desktop",
	compassKey: "Compass-Browser/Compass",
}
var versionPattern = regexp.MustCompile(`^([0-9]{1,9})\.([0-9]{1,9})(?:\.([0-9]{1,9}))?(?:[-~]rc\.([0-9]{1,9}))?$`)
var canaryPattern = regexp.MustCompile(`^[0-9]{8}\.[0-9]{4}$`)

func releaseNumber(s string) ([4]int, bool) {
	var v [4]int
	parts := versionPattern.FindStringSubmatch(s)
	if parts == nil || parts[3] == "" && !canaryPattern.MatchString(s) {
		return v, false
	}
	for i, p := range parts[1:] {
		if p != "" {
			v[i], _ = strconv.Atoi(p)
		}
	}
	if parts[4] == "" {
		v[3] = 1000000000
	}
	return v, true
}
func newerRelease(next, current string) bool {
	a, ok := releaseNumber(next)
	b, valid := releaseNumber(current)
	if !ok || !valid {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

type githubRelease struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
	Assets            []struct {
		Name, Digest, State string
		URL                 string `json:"browser_download_url"`
	}
}

func metadata(url string, into any) error {
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "My-Fedora-Installer")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s · %s", req.URL.Host, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}
func releaseName(key, src, arch, v string) string {
	cpu, x64 := "x86_64", "x64"
	if arch == "arm64" {
		cpu = "aarch64"
		x64 = "arm64"
	} else if arch != "amd64" {
		return ""
	}
	switch key {
	case dshKey:
		name := "deepseek-harness-" + v + "-linux-"
		switch src {
		case "ghrpm":
			return name + cpu + "-unsigned.rpm"
		case "ghdeb":
			return name + arch + "-unsigned.deb"
		case "appimage":
			if arch == "arm64" {
				cpu = "arm64"
			}
			return name + cpu + "-unsigned.AppImage"
		}
	case piKey:
		switch src {
		case "ghrpm":
			return "pi-desktop-" + v + "-" + cpu + ".rpm"
		case "ghdeb":
			return "pi-desktop_" + v + "_" + arch + ".deb"
		case "appimage":
			if arch == "arm64" {
				cpu = "arm64"
			}
			return "PI-Desktop-" + v + "-linux-" + cpu + ".AppImage"
		}
	case happKey:
		if src == "ghrpm" || src == "ghdeb" {
			return "Happ.linux." + x64 + "." + src[2:]
		}
	case compassKey:
		if src == "canary" && arch == "amd64" {
			return "Compass-" + v + "-linux-x64.flatpak"
		}
	}
	return ""
}

// The GitHub latest endpoint can point to the other architecture. Select
// only exact filenames from this project's releases. Never follow URLs
// supplied in descriptions, update requests, profiles or downloaded scripts.
func selectRelease(rows []githubRelease, key, arch, src string) (artifact, error) {
	var best artifact
	for _, row := range rows {
		if row.Draft || row.Prerelease && key != compassKey && key != dshKey {
			continue
		}
		v := strings.TrimPrefix(row.Tag, "v")
		if key == dshKey {
			if strings.HasSuffix(v, "-arm64") && arch != "arm64" {
				continue
			}
			v = strings.TrimSuffix(v, "-arm64")
		}
		if _, ok := releaseNumber(v); !ok || canaryPattern.MatchString(v) != (key == compassKey) || key != dshKey && strings.Contains(v, "rc") || strings.Contains(v, "~") {
			continue
		}
		name := releaseName(key, src, arch, v)
		if name == "" || best.Version != "" && !newerRelease(v, best.Version) {
			continue
		}
		for _, a := range row.Assets {
			if a.Name != name {
				continue
			}
			url := "https://github.com/" + releaseRepos[key] + "/releases/download/" + row.Tag + "/" + name
			sum, ok := strings.CutPrefix(a.Digest, "sha256:")
			raw, err := hex.DecodeString(sum)
			if a.URL != url || a.State != "uploaded" || !ok || err != nil || len(raw) != 32 {
				return artifact{}, fmt.Errorf("не подтверждены адрес и SHA256 файла %s", name)
			}
			best = artifact{URL: url, Version: v, SHA256: strings.ToLower(sum)}
		}
	}
	return best, nil
}

type releaseCache map[string][]githubRelease

func (cache releaseCache) latest(key, arch, src string) (artifact, error) {
	repo := releaseRepos[key]
	if repo == "" {
		return artifact{}, fmt.Errorf("нет источника")
	}
	rows, ok := cache[key]
	if !ok {
		if err := metadata("https://api.github.com/repos/"+repo+"/releases?per_page=6", &rows); err != nil {
			return artifact{}, err
		}
		if len(rows) == 0 {
			return artifact{}, fmt.Errorf("пустой список выпусков %s", repo)
		}
		cache[key] = rows
	}
	return selectRelease(rows, key, arch, src)
}

func (t target) releaseRoutes(c sourceCatalog) {
	if t.platform != "linux" {
		return
	}
	for key := range releaseRepos {
		id := strings.SplitN(key, ":", 2)[1]
		for _, src := range []string{"ghrpm", "ghdeb", "appimage", "canary"} {
			if releaseName(key, src, t.arch, "1.0.0") == "" {
				continue
			}
			if c.Apps[key] == nil {
				c.Apps[key] = route{}
			}
			c.Apps[key][src] = id
		}
	}
	if t.arch == "amd64" {
		c.Apps[discordKey]["discord"] = "discord"
	}
}
func (t target) appOrder(key string) []string {
	if t.platform != "linux" {
		return t.order()
	}
	if key == discordKey {
		return []string{"discord", "flatpak"}
	}
	if key == compassKey {
		return []string{"canary"}
	}
	if releaseRepos[key] != "" {
		switch t.nativeSource() {
		case "rpm":
			return []string{"ghrpm", "appimage"}
		case "apt":
			return []string{"ghdeb", "appimage"}
		}
		return []string{"appimage"}
	}
	return t.order()
}
func (c sourceCatalog) remember(key, arch, src string, a artifact) {
	if c.Pins[key] == nil {
		c.Pins[key] = map[string]map[string]artifact{}
	}
	if c.Pins[key][arch] == nil {
		c.Pins[key][arch] = map[string]artifact{}
	}
	c.Pins[key][arch][src] = a
}
func fileDigest(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("ожидался обычный файл %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (t target) installRelease(key, src, scope string, a artifact, upgrade bool) (string, error) {
	return t.installReleaseMode(key, src, scope, a, upgrade, false)
}
func (t target) installReleaseMode(key, src, scope string, a artifact, upgrade, reinstall bool) (string, error) {
	install := func() (string, error) { return t.applyRelease(key, src, scope, a, upgrade, reinstall) }
	if key == dshKey && upgrade {
		return t.guardDSH(a.Version, install)
	}
	return install()
}
func (t target) applyRelease(key, src, scope string, a artifact, upgrade, reinstall bool) (string, error) {
	id := strings.SplitN(key, ":", 2)[1]
	if src == "canary" {
		if scope != "--user" && scope != "--system" {
			return "", fmt.Errorf("неизвестная область Flatpak")
		}
		return temporary(func(dir string) (string, error) {
			file := filepath.Join(dir, "compass.flatpak")
			if err := download(a, file); err != nil {
				return "", err
			}
			if !upgrade {
				if err := ensureFlathub(t.run); err != nil {
					return "", err
				}
			}
			args := []string{"install", scope, "--noninteractive", "--bundle"}
			if upgrade {
				args = append(args, "--or-update")
			}
			if _, err := t.run("flatpak", append(args, file)...); err != nil {
				return "", err
			}
			ver, err := t.compassVersion(scope)
			if err != nil {
				return "", err
			}
			if ver != a.Version {
				return "", fmt.Errorf("Flatpak не подтвердил версию %s", a.Version)
			}
			return "Compass Canary · " + ver, nil
		})
	}
	return temporary(func(dir string) (string, error) {
		file := filepath.Join(dir, id+"."+strings.TrimPrefix(src, "gh"))
		if err := download(a, file); err != nil {
			return "", err
		}
		if err := t.validatePackage(file, src, id, a.Version); err != nil {
			return "", err
		}
		var err error
		if src == "ghrpm" {
			op := "install"
			if upgrade {
				op = "upgrade"
			}
			if reinstall {
				op = "reinstall"
			}
			_, err = t.run("/usr/bin/pkexec", "/usr/bin/dnf5", "-y", op, file)
		} else {
			_, err = nativeInstall(t.run, "deb", file, upgrade)
		}
		if err != nil {
			return "", err
		}
		now, err := t.releaseInstalled(src, id)
		if err != nil {
			return "", err
		}
		if now != a.Version {
			return "", fmt.Errorf("пакетный менеджер не подтвердил версию %s", a.Version)
		}
		return "Проверено · " + now, nil
	})
}
func (t target) validatePackage(file, src, id, version string) error {
	var details string
	var err error
	if src == "ghrpm" {
		details, err = t.run("rpm", "-qp", "--qf", "%{NAME} %{VERSION} %{ARCH}", file)
	} else if src == "ghdeb" {
		details, err = t.run("dpkg-deb", "--show", "--showformat=${Package} ${Version} ${Architecture}", file)
	} else {
		return fmt.Errorf("неизвестный формат")
	}
	if err != nil {
		return err
	}
	arch := t.arch
	if src == "ghrpm" {
		arch = t.linuxArch()
	}
	if !packageMatches(details, id, version, arch) {
		return fmt.Errorf("не совпали имя, версия или архитектура %s", id)
	}
	return nil
}

func normalizedVersion(v string) string {
	v = strings.ReplaceAll(v, "~rc.", "-rc.")
	if i := strings.LastIndexByte(v, '-'); i > 0 {
		if _, err := strconv.Atoi(v[i+1:]); err == nil {
			v = v[:i]
		}
	}
	return v
}
func packageMatches(line, id, version, arch string) bool {
	f := strings.Fields(line)
	return len(f) == 3 && f[0] == id && normalizedVersion(f[1]) == version && f[2] == arch
}
func (t target) releaseInstalled(src, id string) (string, error) {
	var out string
	var err error
	if src == "ghrpm" {
		out, err = t.run("rpm", "-q", "--qf", "%{VERSION}", id)
	} else {
		out, err = t.run("dpkg-query", "-W", "-f=${Version}", id)
	}
	return normalizedVersion(strings.TrimSpace(out)), err
}
func (t target) compassVersion(scope string) (string, error) {
	raw, err := t.run("flatpak", "list", scope, "--app", "--columns=application,branch,version,origin")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 4 && f[0] == compassID && f[1] == "canary" && f[3] == "compass-origin" && canaryPattern.MatchString(f[2]) {
			return f[2], nil
		}
	}
	return "", nil
}
