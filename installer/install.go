package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
)

var errAURCanceled = errors.New("Сборка AUR прервана в терминале")
var errAuthCanceled = errors.New("Запрос прав администратора отменён")

// Only these fields from approved catalogs can reach the package manager.
// Neither profiles nor HTTP requests supply package IDs, flags or commands.
type extra struct {
	Flatpak      string
	Winget       string
	LinuxX64Only bool
}

func extraApps() (map[string]extra, error) {
	var snapshot struct{ Extras map[string]extra }
	if err := json.Unmarshal(catalog, &snapshot); err != nil {
		return nil, err
	}
	return snapshot.Extras, nil
}

type runner func(string, ...string) (string, error)

func command(name string, args ...string) (string, error) {
	return commandEnv(nil, name, args...)
}
func commandEnv(env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	prepareCommand(cmd)
	if name == "lpstat" || name == "mokutil" || name == "gnome-shell" || name == "apt-cache" || name == "apt-get" || name == "apt" || name == "pacman" || name == "paru" || name == "yay" {
		env = append(env, "LC_ALL=C")
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// DNF5 uses exit status 1 for a positive reboot hint. Preserve
		// the structured answer to distinguish it from a command failure.
		if name == "dnf5" && slices.Contains(args, "needs-restarting") && exitCode(err) == 1 {
			return string(out), err
		}
		if name == "/usr/bin/pkexec" && exitCode(err) == 126 {
			return "", errAuthCanceled
		}
		msg := strings.TrimSpace(string(out) + " " + stderr.String())
		if len(msg) > 900 {
			msg = msg[len(msg)-900:]
		}
		return "", fmt.Errorf("%s: %w %s", name, err, msg)
	}
	return string(out), nil
}

func flathubRemote(run runner, scope string) (bool, error) {
	list, err := run("flatpak", "remotes", scope, "--columns=name,url,options")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "flathub" {
			continue
		}
		if len(fields) < 2 || strings.TrimSuffix(fields[1], "/") != "https://dl.flathub.org/repo" ||
			strings.Contains(line, "no-gpg-verify") || strings.Contains(line, "disabled") {
			return false, fmt.Errorf("проверьте адрес, подписи и состояние источника flathub")
		}
		return true, nil
	}
	return false, nil
}

func installedFlatpaks(run runner) (map[string]bool, error) {
	list, err := run("flatpak", "list", "--app", "--columns=application")
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, id := range strings.Fields(list) {
		ids[id] = true
	}
	return ids, nil
}

func install(app extra, platform string, run runner) (string, error) {
	switch platform {
	case "windows":
		if app.Winget == "" {
			return "", fmt.Errorf("нет версии для Windows")
		}
		// WinGet can report an existing app as a non-zero no-upgrade result.
		found, err := run("winget", "list", "--id", app.Winget, "--exact", "--source", "winget", "--disable-interactivity")
		if err != nil && !missingWinget(err) {
			return "", err
		}
		if err == nil && slices.Contains(strings.Fields(found), app.Winget) {
			return "Уже установлено", nil
		}
		_, err = run("winget", "install", "--id", app.Winget, "--exact", "--source", "winget", "--no-upgrade", "--disable-interactivity")
		if err != nil {
			return "", err
		}
		found, err = run("winget", "list", "--id", app.Winget, "--exact", "--source", "winget", "--disable-interactivity")
		if err != nil {
			return "", fmt.Errorf("не удалось подтвердить установку %s · %w", app.Winget, err)
		}
		rows := knownWinGet(found, map[string]string{app.Winget: app.Winget})
		if len(rows) != 1 {
			return "", fmt.Errorf("WinGet не подтвердил единственную установленную версию %s. Проверьте раздел «Установленные»", app.Winget)
		}
		return "Проверено · " + rows[0].version, nil
	case "linux":
		if app.LinuxX64Only && runtime.GOARCH != "amd64" {
			return "", fmt.Errorf("нет версии для этой архитектуры Linux")
		}
		if app.Flatpak == "" {
			return "", fmt.Errorf("нет версии для Linux")
		}
		ids, err := installedFlatpaks(run)
		if err != nil {
			return "", err
		}
		if ids[app.Flatpak] {
			return "Уже установлено", nil
		}
		if err := ensureFlathub(run); err != nil {
			return "", err
		}
		_, err = run("flatpak", "install", "--user", "--app", "--noninteractive", "flathub", app.Flatpak+"//stable")
		if err != nil {
			return "", err
		}
		return checkFlatpak(app.Flatpak, run)
	default:
		return "", fmt.Errorf("платформа не поддерживается")
	}
}

func managerAvailable() bool {
	name := "flatpak"
	if runtime.GOOS == "windows" {
		name = "winget"
	}
	_, err := exec.LookPath(name)
	return err == nil
}

func ensureFlathub(run runner) error {
	exists, err := flathubRemote(run, "--user")
	if err != nil {
		return err
	}
	if !exists {
		_, err = run("flatpak", "remote-add", "--user", "--if-not-exists", "flathub", "https://dl.flathub.org/repo/flathub.flatpakrepo")
		if err != nil {
			return err
		}
		exists, err = flathubRemote(run, "--user")
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("Flathub не подключён")
		}
	}
	return nil
}
func checkFlatpak(id string, run runner) (string, error) {
	ids, err := installedFlatpaks(run)
	if err != nil {
		return "", err
	}
	if !ids[id] {
		return "", fmt.Errorf("Flatpak не подтвердил установку")
	}
	return "Установлено", nil
}
