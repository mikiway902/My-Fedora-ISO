package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
)

// Windows locks the running executable. Do the swap in a separate copy of
// the current, trusted version, using only paths derived from installPath.
func helperPath(exe string) string {
	if runtime.GOOS == "windows" {
		return exe + ".updater.exe"
	}
	return exe + ".updater"
}

func (d *desktop) handoff() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inspect()
	if !d.current {
		return fmt.Errorf("установленная версия My Fedora изменилась")
	}
	data, err := os.ReadFile(d.exe)
	if err != nil {
		return err
	}
	helper := helperPath(d.exe)
	if err := writeAtomic(helper, data, 0755); err != nil {
		return err
	}
	args := []string{"--finish-update"}
	if d.background && d.prefs.Startup {
		args = append(args, "--background")
	}
	cmd := exec.Command(helper, args...)
	prepareCommand(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func startApp(path string, background bool, token string) (*exec.Cmd, error) {
	var args []string
	if token != "" {
		args = append(args, "--after-update", token)
	}
	if background {
		args = append(args, "--background")
	}
	cmd := exec.Command(path, args...)
	prepareCommand(cmd)
	return cmd, cmd.Start()
}

func replaceApp(path string, data []byte) error {
	// On Windows the old process may still own the executable for a moment
	// after releasing the instance lock.
	for attempt := 0; ; attempt++ {
		err := writeAtomic(path, data, 0755)
		if err == nil {
			return writeAtomic(path+".sha256", []byte(digest(data)), 0600)
		}
		if runtime.GOOS != "windows" || attempt >= 20 {
			return err
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// The new UI explicitly acknowledges startup after its JavaScript has loaded.
// A process that only opens a socket or dies during WebView init isn't healthy.
func (d *desktop) testLaunch(version string) error {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(raw[:])
	file := filepath.Join(d.dir, "ready-"+token)
	defer os.Remove(file)
	cmd, err := startApp(d.exe, d.background, token)
	if err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	timeout := time.NewTimer(60 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return fmt.Errorf("новая версия завершилась при запуске")
		case <-timeout.C:
			_ = cmd.Process.Kill()
			<-exited
			return fmt.Errorf("новая версия не открыла интерфейс")
		case <-tick.C:
			if data, err := os.ReadFile(file); err == nil {
				if string(data) == version {
					return nil
				}
				_ = cmd.Process.Kill()
				<-exited
				return fmt.Errorf("номер версии после запуска не совпадает")
			}
		}
	}
}

func finishUpdate(background bool) error {
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	d := &desktop{dir: filepath.Join(dir, "my-fedora"), background: background}
	if d.exe, err = installPath(); err != nil {
		return err
	}
	if d.source, err = os.Executable(); err != nil || filepath.Clean(d.source) != helperPath(d.exe) {
		return fmt.Errorf("некорректный запуск обновления")
	}
	// Wait for the previous instance, then serialize the replacement. Never
	// overwrite a different manual installation, even after a failed launch.
	lock := flock.New(filepath.Join(d.dir, "instance.lock"))
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(ctx, 100*time.Millisecond)
	if err != nil || !ok {
		return fmt.Errorf("не удалось дождаться выхода из My Fedora")
	}
	defer lock.Unlock()
	d.inspect()
	if !d.current {
		return fmt.Errorf("установленный файл My Fedora изменился")
	}
	if err := readJSON(d.selfPath(), &d.self); err != nil || d.self.Pending == "" {
		return fmt.Errorf("нет ожидающего обновления")
	}
	old, err := os.ReadFile(d.exe)
	if err != nil {
		return err
	}
	version := d.self.Pending
	next, err := d.prepared()
	d.self.Pending = ""
	d.self.Checked = time.Now().Unix()
	d.self.Error = ""
	if e := writeJSON(d.selfPath(), d.self); e != nil {
		return e
	}
	_ = os.Remove(d.exe + ".next")
	_ = os.Remove(d.exe + ".update")
	if err == nil {
		err = replaceApp(d.exe, next)
		if err == nil {
			if err = lock.Unlock(); err != nil {
				return err
			}
			if err = d.testLaunch(version); err == nil {
				return nil
			}
			if ok, e := lock.TryLock(); e != nil || !ok {
				return fmt.Errorf("при откате My Fedora занята другой копией")
			}
		}
		current, e := fileDigest(d.exe)
		if e != nil || (current != digest(next) && current != digest(old)) {
			return fmt.Errorf("файл My Fedora изменился, автоматический откат остановлен")
		}
		if e := replaceApp(d.exe, old); e != nil {
			return fmt.Errorf("не удалось вернуть прежнюю версию: %w", e)
		}
	}
	d.self.Rejected = version
	d.self.Error = fmt.Sprintf("Не удалось установить версию %s (%v). Сохранена версия %s.", version, err, appVersion)
	saveErr := writeJSON(d.selfPath(), d.self)
	if e := lock.Unlock(); e != nil {
		return e
	}
	_, err = startApp(d.exe, background, "")
	return errors.Join(saveErr, err)
}
