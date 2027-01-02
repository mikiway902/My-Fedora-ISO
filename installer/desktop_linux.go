package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

func dataHome() (string, error) {
	dir := os.Getenv("XDG_DATA_HOME")
	if filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share"), err
}
func installPath() (string, error) {
	dir, err := dataHome()
	return filepath.Join(dir, "my-fedora", "app", "my-fedora"), err
}

func desktopEntry(exe string, background bool) ([]byte, error) {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\r\n\x00") {
		return nil, fmt.Errorf("некорректный путь установки")
	}
	arg := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", "\\$", "`", "\\`", "%", "%%").Replace(exe)
	cmd := "\"" + strings.ReplaceAll(arg, `\`, `\\`) + "\""
	if background {
		cmd += " --background"
	}
	return []byte("[Desktop Entry]\nType=Application\nName=My Fedora\nComment=Установка и обновление приложений\nExec=" + cmd + "\nIcon=my-fedora\nTerminal=false\nCategories=System;PackageManager;\nStartupWMClass=my-fedora\n"), nil
}
func installLauncher(exe string) error {
	dir, err := dataHome()
	if err != nil {
		return err
	}
	entry, err := desktopEntry(exe, false)
	if err != nil {
		return err
	}
	if err = writeAtomic(filepath.Join(dir, "icons", "hicolor", "64x64", "apps", "my-fedora.png"), appIcon(), 0644); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, "applications", "my-fedora.desktop"), entry, 0644)
}
func setStartup(exe string, on bool) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "autostart", "my-fedora.desktop")
	entry, err := desktopEntry(exe, true)
	if err != nil {
		return err
	}
	if previous, readErr := os.ReadFile(path); readErr == nil && !bytes.Equal(previous, entry) {
		return fmt.Errorf("запись автозапуска изменена вручную, проверьте %s", path)
	} else if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	if !on {
		err = os.Remove(path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return writeAtomic(path, entry, 0644)
}

func trayHost() bool {
	bus, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var found bool
	return bus.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, "org.kde.StatusNotifierWatcher").Store(&found) == nil && found
}

func prepareCommand(cmd *exec.Cmd) {
	if cmd.Path != "/usr/bin/pkexec" || len(cmd.Args) < 2 || cmd.Args[1] != "/usr/bin/dnf5" {
		return
	}
	// Fedora 45's pkexec preserves the caller's umask. With 077, DNF5
	// creates root-only system state and subsequent unprivileged queries
	// fail. Set the standard mask in the child only, before authorization.
	// The fixed script never interprets package names or paths as shell code.
	cmd.Path = "/usr/bin/sh"
	cmd.Args = append([]string{cmd.Path, "-c", `umask 022; exec "$@"`, "my-fedora"}, cmd.Args...)
}

func appImageLauncher(exe, id, title string) error {
	entry, err := desktopEntry(exe, false)
	if err != nil {
		return err
	}
	cmd := ""
	for _, line := range strings.Split(string(entry), "\n") {
		if strings.HasPrefix(line, "Exec=") {
			cmd = line
		}
	}
	dir, err := dataHome()
	if err != nil {
		return err
	}
	body := "[Desktop Entry]\nType=Application\nName=" + title + "\n" + cmd + "\nTerminal=false\nCategories=Utility;\n"
	// Install a new entry without replacing files that appeared between
	// the initial check and the end of a long download.
	apps := filepath.Join(dir, "applications")
	if err = os.MkdirAll(apps, 0755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(apps, ".my-fedora-launcher-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "launcher")
	if err = os.WriteFile(stage, []byte(body), 0644); err != nil {
		return err
	}
	return os.Link(stage, filepath.Join(apps, "my-fedora-"+id+".desktop"))
}

func (t target) discordShortcut() error {
	exe := filepath.Join(t.discordDir(), "discord")
	link := filepath.Join(t.home, ".local", "bin", "discord")
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		return err
	}
	if err := os.Symlink(exe, link); err != nil {
		return err
	}
	dir, err := dataHome()
	if err != nil {
		return err
	}
	entry, err := desktopEntry(exe, false)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(entry), "\n") {
		if !strings.HasPrefix(line, "Exec=") {
			continue
		}
		path := filepath.Join(dir, "applications", "discord.desktop")
		if _, err = os.Lstat(path); !os.IsNotExist(err) {
			return fmt.Errorf("ярлык уже существует · %s", path)
		}
		body := "[Desktop Entry]\nType=Application\nName=Discord\n" + line + " --url -- %u\nIcon=" + filepath.Join(t.discordDir(), "discord.png") + "\nTerminal=false\nCategories=Network;InstantMessaging;\nMimeType=x-scheme-handler/discord;\n"
		return writeAtomic(path, []byte(body), 0644)
	}
	return fmt.Errorf("не удалось создать ярлык Discord")
}

func systemNotice(message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "notify-send", "--app-name=My Fedora", "--icon=my-fedora", "--", "My Fedora", message)
	_ = cmd.Run()
}
