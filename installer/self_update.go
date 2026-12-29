package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

type selfStatus struct {
	Checked  int64  `json:"checked"`
	Pending  string `json:"pending,omitempty"`
	Error    string `json:"error,omitempty"`
	Rejected string `json:"rejected,omitempty"`
}

func (d *desktop) selfPath() string { return filepath.Join(d.dir, "self-update.json") }

func (d *desktop) selfDue(now time.Time) bool {
	if !d.installed || !d.current || !d.prefs.Self || d.selfCancel != nil || d.self.Pending != "" || d.restarting {
		return false
	}
	interval := 6 * time.Hour
	if d.self.Error != "" {
		interval = time.Hour
	}
	age := now.Sub(time.Unix(d.self.Checked, 0))
	return age < 0 || age >= interval
}

func updateKey() []byte {
	key, _ := assets.ReadFile("data/cosign.pub")
	return key
}

// Called with d.mu held. Network requests do not own the package-manager
// lock or block UI status requests. Only a complete, verified pair is staged.
func (d *desktop) checkSelf(manual bool) error {
	if !d.installed || !d.current {
		return fmt.Errorf("откройте установленную версию My Fedora")
	}
	if d.selfCancel != nil || d.self.Pending != "" || d.restarting {
		return fmt.Errorf("обновление My Fedora уже выполняется или готово")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	d.selfCancel = cancel
	blocked := d.self.Rejected
	if manual {
		blocked = ""
	}
	go func() {
		defer cancel()
		u, binary, err := downloadApp(ctx, fetchApp, updateKey(), blocked)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.selfCancel = nil
		if ctx.Err() == context.Canceled {
			return
		}
		d.self.Checked = time.Now().Unix()
		d.self.Error = ""
		if err == nil && u.Version != "" {
			err = d.stageUpdate(u, binary)
		}
		if err != nil {
			d.self.Error = err.Error()
		}
		if err := writeJSON(d.selfPath(), d.self); err != nil {
			d.self.Error = err.Error()
			d.self.Pending = ""
		}
	}()
	return nil
}

func (d *desktop) stageUpdate(u signedUpdate, binary []byte) error {
	if err := writeAtomic(d.exe+".next", binary, 0600); err != nil {
		return err
	}
	if err := writeJSON(d.exe+".update", u); err != nil {
		return err
	}
	d.self.Pending = u.Version
	// A manual retry or a newer release supersedes the earlier rejection.
	// The helper records a new rejection if this attempt also fails.
	d.self.Rejected = ""
	return nil
}

// Verify the staged data again, including the signature, before replacement.
// No installation path, command, or public key comes from the staged files.
func (d *desktop) prepared() ([]byte, error) {
	var u signedUpdate
	if err := readJSON(d.exe+".update", &u); err != nil {
		return nil, err
	}
	if d.self.Pending == "" || d.self.Pending != u.Version {
		return nil, fmt.Errorf("подготовленное обновление изменилось")
	}
	hash, err := u.expected(updateKey(), appVersion, binaryName(runtime.GOOS, runtime.GOARCH))
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(d.exe + ".next")
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxExecutable {
		return nil, fmt.Errorf("не найден подготовленный файл My Fedora")
	}
	binary, err := os.ReadFile(d.exe + ".next")
	if err != nil {
		return nil, err
	}
	return binary, verifyApp(binary, hash)
}
