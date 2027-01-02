package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type session struct {
	art          sync.Mutex
	hardwareScan sync.Mutex
	desktop      *desktop
	host, path   string
	html         []byte
	store        map[string]extra
	run          runner
	plan         *favoritePlan
	copyPlan     *copyPlan
	busy         sync.Mutex
	installing   atomic.Bool
	saving       atomic.Bool
	scanning     atomic.Bool
}

func (s *session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != s.host || !strings.HasPrefix(r.URL.Path, s.path) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	endpoint := strings.TrimPrefix(r.URL.Path, s.path)
	if endpoint == "" && r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		prefs, err := loadSources()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		raw, _ := json.Marshal(prefs)
		w.Write(bytes.Replace(s.html, []byte("/*SOURCE_PREFS*/null"), raw, 1))
		return
	}
	if r.Method != "POST" || r.Header.Get("Origin") != "http://"+s.host ||
		r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if strings.HasPrefix(endpoint, "updates-") || strings.HasPrefix(endpoint, "desktop-") || endpoint == "activate" {
		s.desktopAPI(w, r, endpoint)
		return
	}
	if endpoint == "hardware" || endpoint == "driver-plan" {
		s.hardwareAPI(w, r, endpoint)
		return
	}
	if endpoint == "appearance" && s.desktop != nil {
		var q struct{ Theme string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&q) != nil || (q.Theme != "system" && q.Theme != "light" && q.Theme != "dark") {
			http.Error(w, "invalid", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := writeJSON(filepath.Join(s.desktop.dir, "appearance.json"), q); err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(q)
		return
	}
	if endpoint == "art" {
		s.artAPI(w, r)
		return
	}
	if endpoint == "offline-list" || endpoint == "offline-plan" {
		s.offlineAPI(w, r, endpoint)
		return
	}
	if endpoint == "journal" {
		s.journalAPI(w)
		return
	}
	if endpoint == "progress" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(currentTransfer())
		return
	}
	if endpoint == "favorites-plan" || endpoint == "favorites-step" || endpoint == "recovery" || endpoint == "discard-plan" || endpoint == "sources" {
		s.favorites(w, r, endpoint)
		return
	}
	if endpoint == "copy-plan" || endpoint == "copy-apply" {
		s.copyAPI(w, r, endpoint)
		return
	}
	if endpoint == "inventory" {
		s.listInstalled(w)
		return
	}
	if endpoint == "catalog" {
		if !s.busy.TryLock() {
			http.Error(w, "busy", 409)
			return
		}
		defer s.busy.Unlock()

		w.Header().Set("Content-Type", "application/json")
		items, store, err := loadCatalog(runtime.GOOS, s.run)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		s.store = store
		json.NewEncoder(w).Encode(map[string]any{"items": items})
		return
	}
	// Direct installs are no longer accepted. Every source must appear in
	// the reviewed one-use plan.
	if endpoint == "install" {
		http.Error(w, "review required", 400)
		return
	}
	http.NotFound(w, r)
}

func serve(listener net.Listener, html []byte, selected []string, browse bool, query string, profile *favoritesRequest, d *desktop) error {
	apps, err := extraApps()
	if err != nil {
		return err
	}
	for _, key := range selected {
		prefix, id, _ := strings.Cut(key, ":")
		if (prefix == "flathub" || prefix == "winget") && len(id) <= 200 && packageID.MatchString(id) {
			continue
		}
		if _, ok := apps[key]; !ok {
			return fmt.Errorf("неизвестное приложение %q", key)
		}
	}
	// A new unguessable path for every launch, with same-origin POSTs only.
	var token [24]byte
	if _, err = rand.Read(token[:]); err != nil {
		return err
	}
	t := host(command)
	db, err := sourcesFor(t)
	if err != nil {
		return err
	}
	_, err = loadSources()
	if err != nil {
		return fmt.Errorf("настройки источников: %w", err)
	}
	aliases := map[string]string{}
	flatIDs := map[string]string{}
	for k, row := range db.Apps {
		if id := row["flatpak"]; id != "" {
			aliases["flathub:"+id] = k
			flatIDs[k] = id
		}
		if id := row["winget"]; id != "" {
			aliases["winget:"+id] = k
		}
	}
	var appearance struct{ Theme string }
	if d != nil {
		_ = readJSON(filepath.Join(d.dir, "appearance.json"), &appearance)
	}
	bridge, _ := json.Marshal(map[string]any{"theme": appearance.Theme, "flatIDs": flatIDs, "routes": db.options(t), "sourceNames": sourceNames, "sourceOrder": t.order(), "aliases": aliases, "desktop": d != nil, "profile": profile, "platform": runtime.GOOS, "arch": runtime.GOARCH, "available": managerAvailable(), "selected": selected, "browse": browse, "query": query})
	s := &session{desktop: d, host: listener.Addr().String(), path: "/" + hex.EncodeToString(token[:]) + "/",
		run: command, html: bytes.Replace(html, []byte("/*BRIDGE*/null"), bridge, 1)}
	if d != nil {
		if err := writeAtomic(filepath.Join(d.dir, "instance"), []byte("http://"+s.host+s.path), 0600); err != nil {
			return err
		}
	}
	return serveWindow(listener, s, openWindow)
}

// Keep the UI loop on the startup thread. Closing the window ends the
// session immediately, allowing any active package manager to finish.
func serveWindow(listener net.Listener, s *session, show func(string, *session) error) error {
	server := &http.Server{Handler: s, ReadTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	err := show("http://"+s.host+s.path, s)
	if stopErr := server.Shutdown(context.Background()); err == nil {
		err = stopErr
	}
	if serveErr := <-done; err == nil && serveErr != http.ErrServerClosed {
		err = serveErr
	}
	return err
}

// A step can run once, in the order reviewed, in the current session only.
func (s *session) favorites(w http.ResponseWriter, r *http.Request, endpoint string) {
	if !s.busy.TryLock() {
		http.Error(w, "busy", 409)
		return
	}
	defer s.busy.Unlock()

	w.Header().Set("Content-Type", "application/json")
	out := json.NewEncoder(w)
	fail := func(message string) { out.Encode(map[string]string{"error": message}) }
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if endpoint == "sources" {
		var prefs sourcePrefs
		db, e := sourcesFor(host(s.run))
		if e != nil || err != nil || json.Unmarshal(raw, &prefs) != nil || prefs.Apps == nil || prefs.validate(db) != nil {
			fail("Неверные настройки источников")
			return
		}
		if e = writeJSON(sourcePath(), prefs); e != nil {
			fail(e.Error())
			return
		}
		s.plan = nil
		out.Encode(prefs)
		return
	}
	if endpoint == "recovery" || endpoint == "discard-plan" {
		_, info := s.pending()
		if endpoint == "discard-plan" {
			var input struct{ ID string }
			if err != nil || json.Unmarshal(raw, &input) != nil || input.ID == "" || input.ID != info.ID {
				fail("План изменился. Обновите список.")
				return
			}
			if err := os.Remove(s.checkpointPath()); err != nil {
				fail(err.Error())
				return
			}
			s.plan = nil
			info = recoverySummary{}
		}
		out.Encode(info)
		return
	}
	if endpoint == "favorites-plan" {
		s.plan = nil
		var req struct {
			planInput
			Resume string `json:"resume"`
		}
		if err != nil || json.Unmarshal(raw, &req) != nil {
			fail("Неверный профиль")
			return
		}
		plan, err := s.review(req.planInput, req.Resume)
		if err != nil {
			fail(err.Error())
			return
		}
		s.plan = plan
		out.Encode(plan)
		return
	}
	var req struct {
		Token string
		Index *int
	}
	if err != nil || json.Unmarshal(raw, &req) != nil || s.plan == nil || s.plan.Token != req.Token || req.Index == nil {
		fail("Повторите проверку перед установкой")
		return
	}
	for i := range s.plan.Steps {
		step := &s.plan.Steps[i]
		if step.execute == nil {
			continue
		}
		if i != *req.Index {
			break
		}
		if err := s.checkpointStep(true, false); err != nil {
			fail("Не удалось сохранить план · " + err.Error())
			return
		}
		run := step.execute
		step.execute = nil
		s.installing.Store(true)
		defer s.installing.Store(false)
		status, err := run()
		s.desktop.record(installHistory(*step, status, err))
		if saveErr := s.checkpointStep(false, err == nil); saveErr != nil {
			err = errors.Join(err, fmt.Errorf("проверьте результат шага, не удалось обновить сохранённый план · %w", saveErr))
		}
		if errors.Is(err, errAuthCanceled) || errors.Is(err, errAURCanceled) {
			out.Encode(map[string]any{"error": err.Error(), "canceled": true})
			return
		}
		if err != nil {
			fail(err.Error())
			return
		}
		out.Encode(map[string]string{"status": status})
		return
	}
	fail("Шаг недоступен. Повторите проверку.")
}
