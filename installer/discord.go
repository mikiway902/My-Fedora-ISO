package main

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Only the launcher is pinned. Discord's own updater fetches the stable
// payload. The archive's system-wide postinst script is never extracted.
var discordLauncher = artifact{
	URL:     "https://stable.dl2.discordapp.net/distro/app/stable/linux/x64/1.0.176/Discord.tar.gz",
	SHA256:  "f54b02eb9b7778a4d7a4524ab7729f61ed3549a856f3e86333012d4456ce4dfc",
	Version: "1.0.176",
}

func latestDiscord() (string, error) {
	var info struct{ Name string }
	if err := metadata("https://discord.com/api/updates/stable?platform=linux", &info); err != nil {
		return "", err
	}
	if _, ok := releaseNumber(info.Name); !ok || strings.Count(info.Name, ".") != 2 || strings.ContainsAny(info.Name, "-~") {
		return "", fmt.Errorf("неверная версия Discord Stable")
	}
	return info.Name, nil
}
func (t target) discordRoot() string {
	if dir := os.Getenv("DISCORD_USER_DATA_DIR"); filepath.IsAbs(dir) {
		return dir
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(t.home, ".config")
	}
	return filepath.Join(dir, "discord")
}
func (t target) discordDir() string { return filepath.Join(t.home, ".local", "opt", "Discord") }
func (t target) discordLocal() bool {
	if t.platform != "linux" || !filepath.IsAbs(t.home) {
		return false
	}
	info, err := os.Stat(filepath.Join(t.discordDir(), "discord"))
	return err == nil && info.Mode().IsRegular()
}
func (t target) discordVersion() (string, error) {
	root := t.discordRoot()
	link, err := os.Readlink(filepath.Join(root, "Discord"))
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	ver := strings.TrimPrefix(filepath.Base(filepath.Dir(link)), "app-")
	if _, ok := releaseNumber(ver); !ok || link != "app-"+ver+"/Discord" {
		return "", fmt.Errorf("нестандартная ссылка Discord")
	}
	var info struct{ Version, ReleaseChannel string }
	if err := readJSON(filepath.Join(root, "app-"+ver, "resources", "build_info.json"), &info); err != nil {
		return "", err
	}
	if info.Version != ver || info.ReleaseChannel != "stable" {
		return "", fmt.Errorf("версия Discord Stable не подтверждена")
	}
	return ver, nil
}
func extractDiscord(path, dir string) error {
	archive, err := os.Open(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	files := map[string]os.FileMode{"discord": 0755, "launcher.conf": 0644, "discord.png": 0644, "updater_bootstrap": 0755}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "Discord/")
		mode, ok := files[name]
		if !ok {
			continue
		}
		if h.Name != "Discord/"+name || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 20<<20 {
			return fmt.Errorf("неверный файл Discord")
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, mode); err != nil {
			return err
		}
		delete(files, name)
	}
	if len(files) != 0 {
		return fmt.Errorf("неполный архив Discord")
	}
	return nil
}
func (t target) installDiscord(upgrade bool, want string) (string, error) {
	return t.installDiscordMode(upgrade, want, false)
}

const discordLauncherHash = "bea0dd247343c7216895784922845716af340d7aa372f00bcfbedf2f5138fb23"

func (t target) installDiscordMode(upgrade bool, want string, reinstall bool) (string, error) {
	if !filepath.IsAbs(t.home) || t.arch != "amd64" || t.platform != "linux" {
		return "", fmt.Errorf("неподходящая система для Discord")
	}
	root := t.discordRoot()
	if upgrade {
		if !t.discordLocal() {
			return "", fmt.Errorf("копия Discord изменилась")
		}
		launch, err := fileDigest(filepath.Join(t.discordDir(), "discord"))
		if err != nil || launch != discordLauncherHash {
			return "", fmt.Errorf("неизвестная версия загрузчика Discord")
		}
		active, _ := filepath.Glob("/proc/[0-9]*/exe")
		for _, link := range active {
			exe, _ := os.Readlink(link)
			if strings.HasPrefix(exe, root+string(os.PathSeparator)) {
				return "", fmt.Errorf("полностью закройте Discord, включая трей, и повторите обновление")
			}
		}
	} else {
		for _, path := range []string{t.discordDir(), filepath.Join(t.home, ".local", "bin", "discord"), filepath.Join(root, "Discord")} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return "", fmt.Errorf("путь уже занят · %s", path)
			}
		}
	}
	parent := filepath.Dir(t.discordDir())
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, ".discord-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, "launcher.tar.gz")
	if err = download(discordLauncher, archive); err != nil {
		return "", err
	}
	if err = extractDiscord(archive, tmp); err != nil {
		return "", err
	}
	if err = os.Remove(archive); err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	if _, err = t.run(filepath.Join(tmp, "updater_bootstrap"), "--no-gui", root, "stable"); err != nil {
		return "", err
	}
	got, err := t.discordVersion()
	if err != nil {
		return "", err
	}
	if got == "" || got != want && !newerRelease(got, want) {
		return "", fmt.Errorf("обновлятор Discord не подтвердил версию %s", want)
	}
	if reinstall {
		file := filepath.Join(t.discordDir(), "discord")
		fresh := filepath.Join(tmp, "discord")
		for _, path := range []string{file, fresh} {
			if hash, e := fileDigest(path); e != nil || hash != discordLauncherHash {
				return "", fmt.Errorf("загрузчик Discord изменился")
			}
		}
		if err = os.Rename(fresh, file); err != nil {
			return "", err
		}
		if hash, e := fileDigest(file); e != nil || hash != discordLauncherHash {
			return "", fmt.Errorf("переустановка загрузчика Discord не подтверждена")
		}
	}
	if !upgrade {
		if err = os.Rename(tmp, t.discordDir()); err != nil {
			return "", err
		}
		if err = t.discordShortcut(); err != nil {
			return "", err
		}
	}
	return "Discord Stable · " + got, nil
}
