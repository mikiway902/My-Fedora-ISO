package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Keep structured fields only. Command output, paths, request bodies and
// redirect URLs can contain private information and never belong here.
type historyEntry struct {
	At      int64  `json:"at"`
	Action  string `json:"action"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
	Outcome string `json:"outcome"`
}

func resultLabel(err error) string {
	switch {
	case err == nil:
		return "Готово"
	case errors.Is(err, errAuthCanceled) || errors.Is(err, errAURCanceled):
		return "Отменено"
	case errors.Is(err, errAppRunning):
		return "Отложено"
	default:
		return "Ошибка"
	}
}
func journalField(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if strings.Contains(s, "://") || strings.ContainsAny(s, `\/`) {
		return ""
	}
	if r := []rune(s); len(r) > 160 {
		return string(r[:160])
	}
	return s
}
func (d *desktop) journalPath() string { return filepath.Join(d.dir, "history.json") }
func (d *desktop) history(now time.Time) ([]historyEntry, error) {
	var rows []historyEntry
	if err := readJSON(d.journalPath(), &rows); err != nil {
		return nil, err
	}
	oldest := now.AddDate(0, 0, -30).Unix()
	rows = slices.DeleteFunc(rows, func(e historyEntry) bool { return e.At < oldest })
	if len(rows) > 500 {
		rows = rows[len(rows)-500:]
	}
	return rows, nil
}
func (d *desktop) record(entries ...historyEntry) {
	if d == nil || d.dir == "" || len(entries) == 0 {
		return
	}
	d.journalMu.Lock()
	defer d.journalMu.Unlock()
	now := time.Now()
	rows, err := d.history(now)
	if err != nil {
		d.journalError = "Не удалось прочитать журнал. Файл сохранён без изменений."
		return
	}
	for _, e := range entries {
		e.At = now.Unix()
		e.Title, e.Source = journalField(e.Title), journalField(e.Source)
		e.Before, e.After = journalField(e.Before), journalField(e.After)
		if e.Title == "" {
			e.Title = "Приложение"
		}
		rows = append(rows, e)
	}
	if len(rows) > 500 {
		rows = rows[len(rows)-500:]
	}
	if err := writeJSON(d.journalPath(), rows); err != nil {
		d.journalError = "Не удалось записать журнал"
		return
	}
	d.journalError = ""
}
func (s *session) journalAPI(w http.ResponseWriter) {
	d := s.desktop
	if d == nil {
		http.Error(w, "unavailable", 404)
		return
	}
	d.journalMu.Lock()
	defer d.journalMu.Unlock()
	rows, err := d.history(time.Now())
	if err != nil {
		d.journalError = "Не удалось прочитать журнал"
	}
	slices.Reverse(rows)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"items": rows, "error": d.journalError})
}
func installHistory(step favoriteStep, status string, err error) historyEntry {
	head, _, _ := strings.Cut(step.Detail, "\n")
	src, _, _ := strings.Cut(head, " · ")
	e := historyEntry{Action: "Установка", Title: step.Title, Source: src, Outcome: resultLabel(err)}
	// Only a single, verified version can be copied from an install result.
	// Everything else (e.g. installation paths and command output) stays out.
	if v, ok := strings.CutPrefix(status, "Проверено · "); ok && err == nil && len(v) <= 80 && len(v) > 0 && v[0] >= '0' && v[0] <= '9' && !strings.ContainsAny(v, " \n\t") {
		e.After = journalField(v)
	}
	return e
}

var operationLabels = map[string]string{"update": "Обновление", "reinstall": "Переустановка", "remove": "Удаление", "restore": "Восстановление", "backup": "Снимок", "rollback": "Откат", "switch-rpm": "Переход на RPM", "switch-flatpak": "Переход на Flatpak", "switch-appimage": "Переход на AppImage"}

func (r *updateReport) outcome(item component, err error) {
	e := historyEntry{Title: item.Title, Action: "Обновление", Source: item.Source, Before: item.Current, After: item.Next, Outcome: resultLabel(err)}
	r.events = append(r.events, e)
}
func dnfRebootHint(raw string) bool {
	var records []struct {
		Type     string `json:"type"`
		Required bool   `json:"reboot_required"`
	}
	if json.Unmarshal([]byte(raw), &records) != nil {
		return false
	}
	for _, r := range records {
		if r.Type == "reboot" && r.Required {
			return true
		}
	}
	return false
}
func (t target) rebootRequired() bool {
	if t.platform == "windows" && t.has("powershell.exe") {
		const script = `if ((Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending') -or (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired')) { 'reboot' }`
		raw, err := t.run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
		return err == nil && strings.TrimSpace(raw) == "reboot"
	}
	if t.platform != "linux" {
		return false
	}
	if _, err := os.Stat("/run/reboot-required"); err == nil {
		return true
	}
	if t.fedora && t.has("dnf5") {
		raw, err := t.run("dnf5", "-q", "--disable-repo=*", "needs-restarting", "--json")
		return (err == nil || exitCode(err) == 1) && dnfRebootHint(raw)
	}
	return false
}
func (r updateReport) notices() []string {
	var out []string
	if len(r.Items) > 0 {
		out = append(out, fmt.Sprintf("Доступно обновлений · %d", len(r.Items)))
	}
	if len(r.Applied) > 0 {
		out = append(out, fmt.Sprintf("Успешно обновлено · %d", len(r.Applied)))
	}
	if len(r.Deferred) > 0 {
		out = append(out, "Закройте приложения, включая трей. Повторим проверку после выхода.")
	}
	if len(r.Errors) > 0 {
		out = append(out, "Некоторые источники или операции недоступны. Подробности в разделе «Обновления».")
	}
	if r.Reboot {
		out = append(out, "Система запрашивает перезагрузку. Сохраните работу.")
	}
	return out
}
func (d *desktop) notifyReport(r updateReport) {
	messages := r.notices()
	var ids []string
	for _, item := range r.Items {
		ids = append(ids, item.Key+":"+item.Next+":"+item.Build)
	}
	ids = append(ids, r.Applied...)
	slices.Sort(ids)
	sum := digest([]byte(strings.Join(append(ids, messages...), "\n")))
	if sum == d.lastNotice {
		return
	}
	d.lastNotice = sum
	if len(messages) == 0 {
		d.notice, d.noticeID = "", ""
		return
	}
	d.notice = strings.Join(messages, " ")
	d.noticeSequence++
	d.noticeID = fmt.Sprintf("%d-%s", d.noticeSequence, sum)
	if d.installed && d.prefs.Notifications {
		go systemNotice(d.notice)
	}
}
