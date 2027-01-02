package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type copyRequest struct {
	Ref      string
	Action   string
	Snapshot string
	Trash    bool
}
type copyPlan struct {
	event   historyEntry
	Token   string   `json:"token"`
	Steps   []string `json:"steps"`
	expires time.Time
	execute action
}
type copyChange struct {
	description string
	run         func() error
	matches     func(installedCopy) bool
}

func (a installedCopy) fingerprint() string {
	data, _ := json.Marshal([]string{a.Key, a.Source, a.Scope, a.ID, a.Path, a.Version, a.build, a.Launcher, a.binding, a.wrapper, a.redirect})
	return digest(data)
}
func (a installedCopy) scopeFlag() string {
	if a.Scope == personal {
		return "--user"
	}
	return "--system"
}
func (a installedCopy) format() string {
	switch {
	case a.flatID != "":
		return "flatpak"
	case a.Source == "RPM":
		return "rpm"
	case a.Source == "AppImage" || a.Key == piKey && a.Scope == personal && a.wrapper != "":
		return "appimage"
	}
	return ""
}

var safePackage = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*$`)

func (t target) actions(r *inventoryReport, c sourceCatalog) {
	for i := range r.Items {
		a := &r.Items[i]
		a.Ref = a.fingerprint()
		if p := t.profileFor(a.Key, a.flatID); p.path != "" {
			a.Profile = p.profile
			a.Actions = append(a.Actions, "backup")
		}
		// Never run an uninstaller from the registry or an arbitrary local file.
		removable := false
		switch {
		case a.flatID != "" && safePackage.MatchString(strings.ReplaceAll(a.ID, "/", ".")):
			if a.Source == "Flatpak · flathub" && strings.HasSuffix(a.ID, "/stable") {
				a.Actions = append(a.Actions, "update", "reinstall")
			}
			removable = true
		case a.aur && !t.has("pkexec"):
			if helper, _ := t.aurTools(); helper != "" {
				a.Actions = append(a.Actions, "update")
			}
		case a.native && t.has("pkexec") && safePackage.MatchString(a.ID):
			if a.Source == "RPM" && !t.fedora && t.native != "zypper" {
				continue
			}
			switch {
			case a.aur:
				if helper, _ := t.aurTools(); helper != "" {
					a.Actions = append(a.Actions, "update")
				}
			case a.Key == "rpm:"+kompasStudy || a.Key == "rpm:"+polynomLibrary:
				// Updates need a local licensed distribution.
			default:
				a.Actions = append(a.Actions, "update", "reinstall")
			}
			removable = true
			if a.Key == dshKey && slices.ContainsFunc(r.Items, func(b installedCopy) bool {
				return b.Key == dshKey && b.Source == "DSH Desktop · локальная сборка"
			}) {
				removable = false
				a.Note = "Удаление недоступно, пока локальная сборка зависит от системной."
			}
		case a.managed:
			if old, _, err := previousImage(*a); err == nil {
				a.Actions = append(a.Actions, "rollback")
				a.Rollback = old.Version
			}
			a.Actions = append(a.Actions, "update", "reinstall")
			removable = true
		case a.Source == "Discord Stable" && t.arch == "amd64":
			a.Actions = append(a.Actions, "update", "reinstall")
		case a.Source == "WinGet" && a.ID != "" && c.Apps[a.Key]["winget"] == a.ID && (a.Scope == machine || a.Scope == personal):
			a.Actions = append(a.Actions, "update")
			removable = true
		case a.Source == "Scoop" && c.Titles[c.keyFor("scoop", a.ID)] != "":
			a.Actions = append(a.Actions, "update")
		}
		if !removable {
			continue
		}
		a.Actions = append(a.Actions, "remove")
		if t.has("gio") {
			a.Trash = t.configToTrash(*a, r.Items)
		}
		if a.format() == "" || a.Source == "RPM" && !t.fedora {
			continue
		}
		for _, dest := range []string{"rpm", "flatpak", "appimage"} {
			if a.format() == dest || slices.ContainsFunc(r.Items, func(b installedCopy) bool { return b.Key == a.Key && b.format() == dest }) {
				continue
			}
			row := c.Apps[a.Key]
			if dest == "rpm" && t.fedora && t.has("pkexec") && (row["rpm"] != "" || row["ghrpm"] != "") ||
				dest == "flatpak" && t.has("flatpak") && row["flatpak"] != "" ||
				dest == "appimage" && row["appimage"] != "" {
				a.Actions = append(a.Actions, "switch-"+dest)
			}
		}
	}
}

// Only a dedicated, unshared configuration directory can be moved to trash.
// Never follow a symlink out of the selected profile or erase Flatpak data.
func (t target) configToTrash(a installedCopy, all []installedCopy) string {
	if t.platform != "linux" || !filepath.IsAbs(t.home) {
		return ""
	}
	var path string
	if a.flatID != "" {
		path = filepath.Join(t.home, ".var/app", a.flatID, "config")
	} else {
		dir := map[string]string{"extra:krita": "krita", "extra:obsidian": "obsidian", "extra:keepassxc": "keepassxc", "extra:vlc": "vlc", "rpm:qbittorrent": "qBittorrent", "rpm:code": "Code", "extra:localsend": "org.localsend.localsend_app", "extra:gimp": "GIMP"}[a.Key]
		if dir == "" {
			return ""
		}
		base := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(base) {
			base = filepath.Join(t.home, ".config")
		}
		path = filepath.Join(base, dir)
	}
	for _, b := range all {
		if b.Ref == a.Ref || b.fingerprint() == a.Ref {
			continue
		}
		if b.Key == a.Key && b.flatID == a.flatID {
			return ""
		}
	}
	rel, e := filepath.Rel(t.home, path)
	if e != nil || !filepath.IsLocal(rel) || rel == "." {
		return ""
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil || real != path {
		return ""
	}
	if st, e := os.Stat(path); e == nil && st.IsDir() {
		return path
	}
	return ""
}

func (s *session) copyAPI(w http.ResponseWriter, r *http.Request, endpoint string) {
	if !s.busy.TryLock() {
		http.Error(w, "busy", 409)
		return
	}
	defer s.busy.Unlock()
	w.Header().Set("Content-Type", "application/json")
	out := json.NewEncoder(w)
	fail := func(e error) { out.Encode(map[string]string{"error": e.Error()}) }
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		fail(err)
		return
	}
	if endpoint == "copy-plan" {
		s.copyPlan = nil
		var req copyRequest
		if json.Unmarshal(raw, &req) != nil || req.Ref == "" {
			fail(fmt.Errorf("некорректный выбор"))
			return
		}
		plan, err := host(s.run).prepareCopy(req)
		if err != nil {
			fail(err)
			return
		}
		s.copyPlan = plan
		out.Encode(plan)
		return
	}
	plan := s.copyPlan
	s.copyPlan = nil
	var req struct{ Token string }
	if plan == nil || json.Unmarshal(raw, &req) != nil || req.Token != plan.Token || time.Now().After(plan.expires) {
		fail(fmt.Errorf("повторите предпросмотр"))
		return
	}
	s.installing.Store(true)
	defer s.installing.Store(false)
	s.plan = nil
	status, err := plan.execute()
	plan.event.Outcome = resultLabel(err)
	s.desktop.record(plan.event)
	if err != nil {
		fail(err)
		return
	}
	out.Encode(map[string]string{"status": status})
}

func (t target) checkedCopies() ([]installedCopy, error) {
	r := t.installedApps()
	if len(r.Errors) > 0 {
		return nil, fmt.Errorf("неполная проверка установок · %s", strings.Join(r.Errors, " · "))
	}
	return r.Items, nil
}
func groupIDs(all []installedCopy, key string) []string {
	var ids []string
	for _, a := range all {
		if a.Key == key {
			ids = append(ids, a.Ref)
		}
	}
	slices.Sort(ids)
	return ids
}
func findCopy(all []installedCopy, ref string) (installedCopy, error) {
	var selected installedCopy
	for _, a := range all {
		if a.Ref == ref {
			if selected.Ref != "" {
				return installedCopy{}, fmt.Errorf("неоднозначный выбор копии")
			}
			selected = a
		}
	}
	if selected.Ref == "" {
		return selected, fmt.Errorf("состав или версия программ изменились, обновите список")
	}
	return selected, nil
}
func (t target) prepareCopy(req copyRequest) (*copyPlan, error) {
	all, err := t.checkedCopies()
	if err != nil {
		return nil, err
	}
	a, err := findCopy(all, req.Ref)
	if err != nil {
		return nil, err
	}
	if !(slices.Contains(a.Actions, req.Action) || req.Action == "restore" && a.Profile != "") || req.Trash && (req.Action != "remove" || a.Trash == "") {
		return nil, fmt.Errorf("действие недоступно для выбранной копии")
	}
	var saved receipt
	if req.Action == "remove" && a.managed {
		saved, _, _ = savedAppImage(a)
	}
	var trashInfo os.FileInfo
	if req.Trash {
		trashInfo, err = os.Lstat(a.Trash)
		if err != nil || !trashInfo.IsDir() {
			return nil, fmt.Errorf("каталог настроек изменился")
		}
	}
	var nonce [24]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	plan := &copyPlan{event: historyEntry{Title: a.Title, Source: a.Source, Before: a.Version, Action: operationLabels[req.Action]}, Token: hex.EncodeToString(nonce[:]), expires: time.Now().Add(10 * time.Minute)}
	plan.Steps = append(plan.Steps, strings.Join([]string{a.Title, a.Source, a.Scope, a.ID, a.Version}, " · "))
	if a.Path != "" {
		plan.Steps = append(plan.Steps, a.Path)
	}
	if a.Source == "WinGet" && req.Action == "remove" {
		plan.Steps = append(plan.Steps, "WinGet вызовет штатное удаление этой версии. Сохранение пользовательских данных зависит от деинсталлятора программы.")
	}
	if a.Launcher != "" {
		plan.Steps = append(plan.Steps, "Ярлык выбранной копии · "+a.Launcher)
	}
	if a.Note != "" {
		plan.Steps = append(plan.Steps, a.Note)
	}
	if a.Profile != "" && slices.ContainsFunc(all, func(b installedCopy) bool {
		return b.Ref != a.Ref && b.Profile == a.Profile
	}) {
		plan.Steps = append(plan.Steps, "Настройки общие для нескольких копий. Восстановление затронет весь профиль.")
	}
	p := t.profileFor(a.Key, a.flatID)
	prefs, raw, err := p.capture()
	if err != nil {
		return nil, err
	}
	if req.Action == "restore" {
		snap, err := readSnapshot(req.Snapshot)
		if err != nil {
			return nil, err
		}
		if snap.Profile != p.profile || raw == nil {
			return nil, fmt.Errorf("нужен существующий профиль этой программы")
		}
		plan.Steps = append(plan.Steps, "Восстановить · "+snap.Created.Local().Format("02.01.2006 15:04:05")+" · "+snap.Data.summary())
	}
	if prefs.summary() != "" {
		plan.Steps = append(plan.Steps, "Резервная копия настроек и состояния плагинов · "+prefs.summary())
	} else if req.Action == "backup" {
		return nil, fmt.Errorf("нет поддерживаемых настроек в текущем профиле")
	} else {
		plan.Steps = append(plan.Steps, "Нет поддерживаемых параметров для резервной копии.")
	}
	var change copyChange
	dest, move := strings.CutPrefix(req.Action, "switch-")
	var rpmIDs []string
	if (move || req.Action == "remove") && a.Source == "RPM" {
		rpmIDs, err = t.rpmRemoval(a)
		if err != nil {
			return nil, err
		}
	}
	if req.Action == "rollback" {
		change, err = t.rollbackChange(a)
		if err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, change.description)
	}
	if move || req.Action == "update" || req.Action == "reinstall" {
		c, e := sourcesFor(t)
		if e != nil {
			return nil, e
		}
		change, err = t.planChange(c, a, req.Action, dest)
		if err != nil {
			return nil, err
		}
		plan.Steps = append(plan.Steps, change.description)
	}
	if move || req.Action == "remove" {
		msg := "Удалить выбранную копию · " + a.ID
		if move {
			msg = "Проверить новую копию и только затем удалить прежнюю · " + a.ID
		}
		plan.Steps = append(plan.Steps, msg)
		if saved.SHA256 != "" {
			plan.Steps = append(plan.Steps, "Удалить сохранённую копию AppImage "+saved.Version+" · SHA256 "+saved.SHA256)
		}
		if len(rpmIDs) > 1 {
			plan.Steps = append(plan.Steps, "Вместе с приложением будут удалены связанные пакеты той же сборки · "+strings.Join(rpmIDs[1:], ", "))
		}
		if req.Trash {
			plan.Steps = append(plan.Steps, "Переместить в корзину весь каталог настроек · "+a.Trash)
		} else if a.Source != "WinGet" {
			plan.Steps = append(plan.Steps, "Сохранить пользовательские настройки на месте. Другой формат может использовать отдельный профиль.")
		}
	}
	if a.Source == "WinGet" && a.Scope == machine || a.native || dest == "rpm" || a.Scope == machine && a.flatID != "" {
		plan.Steps = append(plan.Steps, "Могут потребоваться права администратора. Установка может добавить зависимости.")
	}
	if req.Action != "backup" {
		plan.Steps = append(plan.Steps, "Полностью закройте приложение, включая значок в трее.")
	}
	initial := groupIDs(all, a.Key)
	plan.execute = func() (string, error) {
		live, err := t.checkedCopies()
		if err != nil {
			return "", err
		}
		now, e := findCopy(live, a.Ref)
		if e != nil || !slices.Equal(initial, groupIDs(live, a.Key)) || !slices.Equal(now.Actions, a.Actions) || now.Trash != a.Trash {
			return "", fmt.Errorf("установки изменились, повторите проверку")
		}
		if req.Action != "backup" && activeProcesses(t).copyBusy(a) {
			return "", errAppRunning
		}
		latest, e := p.read()
		if e != nil || digest(latest) != digest(raw) {
			return "", fmt.Errorf("настройки изменились, повторите проверку")
		}
		if req.Action == "restore" {
			return "Настройки восстановлены", p.restore(req.Snapshot, raw)
		}
		backup, e := saveSnapshot(p.profile, prefs)
		if e != nil {
			return "", e
		}
		if req.Action == "backup" {
			return "Копия сохранена · " + backup, nil
		}
		others := slices.DeleteFunc(slices.Clone(initial), func(id string) bool { return id == a.Ref })
		if change.run != nil {
			if e = change.run(); e != nil {
				return "", e
			}
			live, e = t.checkedCopies()
			if e != nil {
				return "", e
			}
			var matched []installedCopy
			for _, b := range live {
				if b.Key == a.Key && change.matches(b) {
					matched = append(matched, b)
				}
			}
			if len(matched) != 1 {
				return "", fmt.Errorf("не удалось подтвердить новую копию или версию")
			}
			plan.event.After = matched[0].Version
			others = append(others, matched[0].Ref)
			slices.Sort(others)
			expected := slices.Clone(others)
			if move {
				expected = append(expected, a.Ref)
				slices.Sort(expected)
			}
			if !slices.Equal(expected, groupIDs(live, a.Key)) {
				return "", fmt.Errorf("состав копий изменился, проверьте список")
			}
			if !move {
				return "Результат проверен · " + matched[0].ID + " " + matched[0].Version, nil
			}
		}
		if saved.SHA256 != "" {
			if current, _, err := savedAppImage(a); err != nil || current != saved {
				return "", fmt.Errorf("сохранённая копия изменилась, повторите предпросмотр")
			}
		}
		if err := t.removeCopy(a, rpmIDs); err != nil {
			if move {
				return "", fmt.Errorf("новая копия проверена, не удалось удалить прежнюю · %w", err)
			}
			return "", err
		}
		remaining, e := t.checkedCopies()
		if e != nil {
			return "", e
		}
		if !slices.Equal(others, groupIDs(remaining, a.Key)) {
			return "", fmt.Errorf("удаление выбранной копии без изменения остальных не подтверждено")
		}
		if saved.SHA256 != "" {
			if err := removeSavedAppImage(a, saved); err != nil {
				return "", fmt.Errorf("приложение удалено, проверьте резервную копию · %w", err)
			}
		}
		if req.Trash {
			dir, statErr := os.Lstat(a.Trash)
			if statErr != nil || !os.SameFile(dir, trashInfo) || t.configToTrash(a, remaining) != a.Trash {
				return "", fmt.Errorf("программа удалена, каталог настроек изменился")
			}
			if _, e = t.run("gio", "trash", "--", a.Trash); e != nil {
				return "", fmt.Errorf("программа удалена, настройки остались · %w", e)
			}
			if _, e = os.Lstat(a.Trash); !os.IsNotExist(e) {
				return "", fmt.Errorf("перемещение настроек не подтверждено")
			}
		}
		if move {
			return "Формат изменён, прежняя копия удалена", nil
		}
		return "Удаление выбранной копии проверено", nil
	}
	return plan, nil
}
