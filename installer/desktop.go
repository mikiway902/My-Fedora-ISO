package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofrs/flock"
)

type preferences struct {
	Notifications bool `json:"notifications"`
	Self          bool `json:"self"`
	Startup       bool `json:"startup"`
	ToTray        bool `json:"toTray"`
	Check         bool `json:"check"`
	Auto          bool `json:"auto"`
	Hours         int  `json:"hours"`
}

type desktop struct {
	journalMu                      sync.Mutex
	journalError                   string
	notice, lastNotice, noticeID   string
	noticeSequence                 uint64
	waiting                        map[string]queuedUpdate
	self                           selfStatus
	selfCancel                     context.CancelFunc
	restarting                     bool
	startupID                      string
	openUpdates                    bool
	dir, source, exe               string
	lock                           *flock.Flock
	mu                             sync.Mutex
	prefs                          preferences
	result                         updateReport
	running                        string
	installed, current, background bool
	tray                           atomic.Bool
	startOnce                      sync.Once
	// Native window requests are executed by the UI thread.
	dispatch func(windowAction)
	done     chan struct{}
	wake     chan struct{}
}
type windowAction int

const (
	showApp windowAction = iota
	quitApp
)

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".my-fedora-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(mode)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func readJSON(path string, dst any) error {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(path string, src any) error {
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return writeAtomic(path, data, 0600)
}

var localSession = regexp.MustCompile(`^http://127\.0\.0\.1:[0-9]{1,5}/[a-f0-9]{48}/$`)

// A second normal launch raises the existing window, even if it is in the tray.
func activate(dir string) error {
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 10; i++ {
		raw, err := os.ReadFile(filepath.Join(dir, "instance"))
		if err == nil && localSession.Match(raw) {
			url := string(raw)
			req, _ := http.NewRequest("POST", url+"activate", nil)
			req.Header.Set("Origin", "http://"+req.Host)
			req.Header.Set("Content-Type", "application/json")
			if res, err := client.Do(req); err == nil {
				res.Body.Close()
				if res.StatusCode == 204 {
					return nil
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("My Fedora уже запущена. Откройте её из трея")
}

func newDesktop(background bool) (*desktop, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(config, "my-fedora")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(dir, "instance.lock"))
	ok, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !ok {
		if background {
			return nil, nil
		}
		return nil, activate(dir)
	}
	d := &desktop{dir: dir, lock: lock, background: background, done: make(chan struct{}), wake: make(chan struct{}, 1), prefs: preferences{Hours: 12, Self: true}}
	defer func() {
		if err != nil {
			lock.Unlock()
		}
	}()
	d.source, err = os.Executable()
	if err != nil {
		return nil, err
	}
	d.exe, err = installPath()
	if err != nil {
		return nil, err
	}
	if err = readJSON(filepath.Join(dir, "settings.json"), &d.prefs); err != nil {
		return nil, err
	}
	if err = d.prefs.validate(); err != nil {
		return nil, err
	}
	// Display the previous results after login. The command fields are not
	// serialized. Manual updates always re-scan against the reviewed versions.
	var last updateReport
	if readJSON(filepath.Join(dir, "last-check.json"), &last) == nil {
		d.result = last
	}
	d.inspect()
	if readJSON(d.selfPath(), &d.self) != nil || (d.self.Pending != "" && !newerRelease(d.self.Pending, appVersion)) {
		d.self = selfStatus{}
	}
	if background && (!d.installed || !d.prefs.Startup) {
		lock.Unlock()
		return nil, nil
	}
	return d, nil
}

func (d *desktop) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	close(d.done)
	if d.selfCancel != nil {
		d.selfCancel()
	}
	_ = os.Remove(filepath.Join(d.dir, "instance"))
	_ = d.lock.Unlock()
}

func (d *desktop) inspect() {
	d.installed, d.current = false, false
	info, err := os.Lstat(d.exe)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	marker, err := os.ReadFile(d.exe + ".sha256")
	if err != nil {
		return
	}
	installed, err := os.ReadFile(d.exe)
	if err != nil || string(marker) != fmt.Sprintf("%x", sha256.Sum256(installed)) {
		return
	}
	d.installed = true
	if running, err := os.Stat(d.source); err == nil && os.SameFile(info, running) {
		d.current = true
		return
	}
	raw, err := os.ReadFile(d.source)
	d.current = err == nil && bytes.Equal(installed, raw)
}

func (d *desktop) install() error {
	d.inspect()
	if !d.installed {
		if _, err := os.Lstat(d.exe); !os.IsNotExist(err) {
			return fmt.Errorf("файл %s уже существует и не принадлежит этой установке", d.exe)
		}
	}
	if !d.current {
		data, err := os.ReadFile(d.source)
		if err != nil {
			return err
		}
		if err = writeAtomic(d.exe, data, 0755); err != nil {
			return err
		}
		if err = writeAtomic(d.exe+".sha256", []byte(fmt.Sprintf("%x", sha256.Sum256(data))), 0600); err != nil {
			return err
		}
	}
	if err := installLauncher(d.exe); err != nil {
		return err
	}
	p := d.prefs
	if !d.installed {
		p.ToTray = true
	}
	d.installed, d.current = true, true
	return d.configure(p)
}

func (p preferences) validate() error {
	if (p.Hours != 6 && p.Hours != 12 && p.Hours != 24) || (p.Auto && !p.Check) || (p.Startup && !p.ToTray) {
		return fmt.Errorf("неверное сочетание настроек обновлений")
	}
	return nil
}

func (d *desktop) configure(p preferences) error {
	if err := p.validate(); err != nil {
		return err
	}
	if (p.Startup || p.ToTray || p.Check) && !d.installed {
		return fmt.Errorf("сначала установите My Fedora")
	}
	if p.Startup != d.prefs.Startup {
		if err := setStartup(d.exe, p.Startup); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(d.dir, "settings.json"), p); err != nil {
		if p.Startup != d.prefs.Startup {
			_ = setStartup(d.exe, d.prefs.Startup)
		}
		return err
	}
	d.prefs = p
	if !p.Self && d.selfCancel != nil {
		d.selfCancel()
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *session) desktopAPI(w http.ResponseWriter, r *http.Request, endpoint string) {
	d := s.desktop
	w.Header().Set("Content-Type", "application/json")
	out := json.NewEncoder(w)
	if d == nil {
		http.NotFound(w, r)
		return
	}
	if endpoint == "activate" {
		d.mu.Lock()
		dispatch := d.dispatch
		d.mu.Unlock()
		if dispatch == nil {
			http.Error(w, "starting", 503)
			return
		}
		dispatch(showApp)
		w.WriteHeader(204)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if endpoint == "desktop-ready" {
		if d.startupID != "" {
			err = writeAtomic(filepath.Join(d.dir, "ready-"+d.startupID), []byte(appVersion), 0600)
			if err == nil {
				d.startupID = ""
			}
		}
	} else if (d.running != "" || d.restarting) && endpoint != "updates-status" {
		err = fmt.Errorf("дождитесь завершения операции")
	} else {
		switch endpoint {
		case "updates-status":
		case "updates-cancel-wait":
			d.waiting = nil
		case "desktop-self-check":
			err = d.checkSelf(true)
		case "desktop-self-restart":
			if !d.current || d.self.Pending == "" || d.dispatch == nil || s.saving.Load() || !s.busy.TryLock() {
				err = fmt.Errorf("перезапуск сейчас недоступен")
			} else {
				// Keep the action lock through shutdown so no installer can
				// start between the restart request and the window closing.
				d.restarting = true
				d.dispatch(quitApp)
			}
		case "desktop-install":
			err = d.install()
			if err == nil {
				go s.startTray()
			}
		case "desktop-settings":
			var p preferences
			if err = json.Unmarshal(raw, &p); err == nil {
				err = d.configure(p)
			}
		case "updates-check", "updates-apply":
			var req updateRequest
			if err = json.Unmarshal(raw, &req); err == nil {
				err = s.beginUpdates(endpoint == "updates-apply", req, false)
			}
		default:
			http.NotFound(w, r)
			return
		}
	}
	if err != nil {
		out.Encode(map[string]string{"error": err.Error()})
		return
	}
	out.Encode(map[string]any{
		"waiting": d.waitingTitles(), "notice": d.notice, "noticeID": d.noticeID,
		"version": appVersion, "self": d.self, "selfChecking": d.selfCancel != nil, "restarting": d.restarting,
		"awaitingReady": d.startupID != "", "saving": s.saving.Load(),
		"installed": d.installed, "current": d.current, "path": d.exe,
		"prefs": d.prefs, "tray": d.tray.Load(), "running": d.running,
		"result": d.result, "openUpdates": d.openUpdates,
	})
	d.openUpdates = false
}
