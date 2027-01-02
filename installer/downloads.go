package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// URL and digest are pinned together at build time. HEAD tests availability,
// never establishes trust in the content downloaded after confirmation.
func checkDownload(a artifact) (bool, error) {
	if !strings.HasPrefix(a.URL, "https://github.com/") && a != discordLauncher || len(a.SHA256) != 64 {
		return false, fmt.Errorf("нет проверенной сборки")
	}
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: secureRedirect}
	resp, err := client.Head(a.URL)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		return true, nil
	case 404, 410:
		return false, nil
	}
	return false, fmt.Errorf("проверка загрузки · %s", resp.Status)
}

func directInstall(t target, c sourceCatalog, key, src string, update bool) (string, error) {
	apply := func() (string, error) { return applyDirect(t, c, key, src, update) }
	if key == dshKey && update {
		return t.guardDSH(c.Pins[key][t.arch][src].Version, apply)
	}
	return apply()
}
func applyDirect(t target, c sourceCatalog, key, src string, update bool) (string, error) {
	id := c.Apps[key][src]
	pin := c.Pins[key][t.arch][src]
	if src == "appimage" {
		return t.writeAppImage(c, key, update, download)
	}
	return temporary(func(dir string) (string, error) {
		file := filepath.Join(dir, id+"."+src)
		if err := download(pin, file); err != nil {
			return "", err
		}
		switch src {
		case "deb":
			info, err := t.run("dpkg-deb", "--show", "--showformat=${Package} ${Version} ${Architecture}", file)
			if err != nil {
				return "", err
			}
			fields := strings.Fields(info)
			if len(fields) != 3 || fields[0] != id || fields[2] != t.arch && fields[2] != "all" || !directVersionMatches(src, fields[1], pin.Version) {
				return "", fmt.Errorf("не совпали имя, версия или архитектура DEB для %s", id)
			}
			if _, err := nativeInstall(t.run, src, file, update); err != nil {
				return "", err
			}
			live, err := t.inventory("apt", c)
			if err != nil {
				return "", err
			}
			if live[id] != fields[1] {
				return "", fmt.Errorf("не удалось подтвердить установку %s версии %s", id, fields[1])
			}
		case "exe", "msi":
			path := strings.ReplaceAll(file, "'", "''")
			script := "$ErrorActionPreference='Stop'; $p='" + path + "'; " + `if ((Get-AuthenticodeSignature -LiteralPath $p).Status -ne 'Valid'){ throw 'Invalid Authenticode signature' }; $process=Start-Process -FilePath $p -Wait -PassThru; exit $process.ExitCode`
			if _, err := t.run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script); err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("неверный тип загрузки")
		}
		return "Установлено", nil
	})
}

func (t target) installSource(c sourceCatalog, key, src string) (string, error) {
	r := newResolver(t, c, sourcePrefs{}, nil)
	if existing, err := r.existing(key); err != nil {
		return "", err
	} else if existing != "" {
		return "Уже установлено · " + existing, nil
	}
	a := c.Apps[key]
	id := a[src]
	var err error
	check := src
	status := "Установка проверена"
	switch src {
	case "discord":
		return t.installDiscord(false, c.Pins[key][t.arch][src].Version)
	case "ghrpm", "ghdeb", "canary":
		return t.installRelease(key, src, "--user", c.Pins[key][t.arch][src], false)
	case "flatpak", "winget":
		return install(extra{Flatpak: a["flatpak"], Winget: a["winget"]}, t.platform, t.run)
	case "apt", "pacman", "zypper":
		_, err = nativeInstall(t.run, src, id, false)
	case "scoop":
		_, err = scoop(t.run, "install", id)
	case "aur":
		err = t.buildAUR(id)
	case "deb", "appimage", "exe", "msi":
		status, err = directInstall(t, c, key, src, false)
		if src == "deb" {
			check = "apt"
		}
	default:
		return "", fmt.Errorf("нет способа установки")
	}
	if err != nil {
		return "", err
	}
	inv, err := t.inventory(check, c)
	if err != nil {
		return "", err
	}
	if inv[id] == "" {
		if src == "aur" {
			return "", fmt.Errorf("Pacman не нашёл %s. Сборка AUR отменена или завершилась с ошибкой. Проверьте вывод терминала", id)
		}
		return "", fmt.Errorf("не удалось подтвердить установку %s", id)
	}
	if src != "appimage" && c.Pins[key][t.arch][src].URL != "" {
		if !directVersionMatches(src, inv[id], c.Pins[key][t.arch][src].Version) {
			return "", fmt.Errorf("не удалось подтвердить версию %s · установлена %s", id, inv[id])
		}
		if err = saveReceipt(key, src, inv[id], c.Pins[key][t.arch][src]); err != nil {
			return "", err
		}
	}
	version := inv[id]
	if src == "appimage" {
		version = c.Pins[key][t.arch][src].Version
	}
	if version != "" && version != "present" {
		return "Проверено · " + version, nil
	}
	return status, nil
}
func (t target) buildAUR(id string) error {
	if t.platform != "linux" || t.native != "pacman" || !safePackage.MatchString(id) {
		return fmt.Errorf("неверный пакет AUR")
	}
	helper, term := t.aurTools()
	if helper == "" {
		return fmt.Errorf("нужны paru или yay и терминал")
	}
	args := []string{helper, "-S", "--aur", "--needed", id}
	if term != "kitty" {
		args = append([]string{"-e"}, args...)
	}
	_, err := t.run(term, args...)
	if exitCode(err) == 130 {
		return errAURCanceled
	}
	return err
}

func (p *favoritePlan) verified(title, detail string, pin artifact, fn action) {
	ok, err := checkDownload(pin)
	if err != nil {
		p.add(title, detail+" · "+err.Error(), nil)
		return
	}
	if !ok {
		p.add(title, "Сборка отсутствует · "+detail, nil)
		return
	}
	p.add(title, detail, fn)
}

func (t target) writeAppImage(c sourceCatalog, key string, update bool, fetch func(artifact, string) error) (string, error) {
	id, pin := c.Apps[key]["appimage"], c.Pins[key][t.arch]["appimage"]
	if !safePackage.MatchString(id) || !filepath.IsAbs(t.home) {
		return "", fmt.Errorf("неверный путь AppImage")
	}
	dir := filepath.Join(t.home, "Applications")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, id+".AppImage")
	var old receipt
	if update {
		live, err := managedReceipt(key, dest)
		if err != nil {
			return "", err
		}
		old = live
	}
	launcher := filepath.Join(t.dataHome(), "applications", "my-fedora-"+id+".desktop")
	if _, e := os.Lstat(launcher); !os.IsNotExist(e) && (!update || launchPath(desktopCommand(smallText(launcher))) != dest) {
		return "", fmt.Errorf("ярлык AppImage уже занят или изменён")
	}
	tmp, err := os.MkdirTemp(dir, ".my-fedora-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "download")
	if err = fetch(pin, file); err != nil {
		return "", err
	}
	if err = os.Chmod(file, 0755); err != nil {
		return "", err
	}
	if update {
		err = swapImage(key, dest, file, old, receipt{"appimage", "present", pin.Version, pin.SHA256})
	} else {
		err = os.Link(file, dest)
	}
	if err != nil {
		return "", err
	}
	if hash, e := fileDigest(dest); e != nil || hash != pin.SHA256 {
		return "", fmt.Errorf("не удалось подтвердить установленный AppImage %s", id)
	}
	if update {
		return dest, nil
	}
	if err = appImageLauncher(dest, id, c.Titles[key]); err == nil {
		if err = saveReceipt(key, "appimage", "present", pin); err != nil {
			if launchPath(desktopCommand(smallText(launcher))) == dest {
				_ = os.Remove(launcher)
			}
		}
	}
	if err != nil {
		if hash, e := fileDigest(dest); e == nil && hash == pin.SHA256 {
			_ = os.Remove(dest)
		}
		return "", err
	}
	return dest, nil
}
