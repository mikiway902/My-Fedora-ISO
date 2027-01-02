package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Check reverse dependencies without privileges before offering removal or
// installing an alternate format. Some Fedora applications (e.g. Geany)
// require a same-build library subpackage that itself requires the app.
// Only include direct, version-locked siblings, never arbitrary dependents.
func (t target) rpmRemoval(a installedCopy) ([]string, error) {
	if !a.native || a.Source != "RPM" || !safePackage.MatchString(a.ID) {
		return nil, fmt.Errorf("неизвестный пакет RPM")
	}
	_, err := t.run("rpm", "-e", "--test", a.ID)
	if err == nil {
		return []string{a.ID}, nil
	}
	blocked := fmt.Errorf("RPM не подтвердил безопасное удаление %s. Проверьте зависимости. %w", a.ID, err)
	dot := strings.LastIndex(a.ID, ".")
	if dot < 1 || a.Version == "" {
		return nil, blocked
	}
	name, arch := a.ID[:dot], a.ID[dot+1:]
	requires, err := t.run("rpm", "-q", "--requires", a.ID)
	if err != nil {
		return nil, blocked
	}
	const format = "%{NAME}\t%{ARCH}\t%{EVR}\t%{SOURCERPM}\n"
	main, err := t.run("rpm", "-q", "--qf", format, a.ID)
	row := strings.Split(strings.TrimSuffix(main, "\n"), "\t")
	if err != nil || len(row) != 4 || row[0] != name || row[1] != arch || row[2] != a.Version || !strings.HasSuffix(row[3], ".src.rpm") {
		return nil, blocked
	}
	parents, err := t.run("rpm", "-q", "--whatrequires", name, "--qf", format)
	if err != nil {
		return nil, blocked
	}
	ids := []string{a.ID}
	for _, line := range strings.Split(strings.TrimSuffix(parents, "\n"), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || !safePackage.MatchString(f[0]) || !strings.HasPrefix(f[0], name+"-") ||
			!slices.Equal(row[1:], f[1:]) || !slices.Contains(strings.Split(requires, "\n"), f[0]+" = "+a.Version) {
			return nil, blocked
		}
		ids = append(ids, f[0]+"."+arch)
	}
	if len(ids) < 2 {
		return nil, blocked
	}
	slices.Sort(ids[1:])
	if _, err := t.run("rpm", append([]string{"-e", "--test"}, ids...)...); err != nil {
		return nil, blocked
	}
	return ids, nil
}

func (t target) removeCopy(a installedCopy, rpmIDs []string) error {
	var err error
	switch {
	case a.Source == "WinGet":
		return t.winGetRun(a, "uninstall", a.Version)
	case a.flatID != "":
		_, err = t.run("flatpak", "uninstall", a.scopeFlag(), "--app", "--noninteractive", "app/"+a.ID)
	case a.native && safePackage.MatchString(a.ID):
		// Never authorize cascading removals. Fail on reverse dependencies.
		switch a.Source {
		case "RPM":
			live, e := t.rpmRemoval(a)
			if e != nil {
				return e
			}
			if !slices.Equal(live, rpmIDs) {
				return fmt.Errorf("зависимости RPM изменились, повторите предпросмотр")
			}
			_, err = t.run("/usr/bin/pkexec", append([]string{"/usr/bin/rpm", "-e"}, rpmIDs...)...)
		case "APT":
			_, err = t.run("/usr/bin/pkexec", "/usr/bin/dpkg", "--remove", a.ID)
		case "Pacman":
			_, err = t.run("/usr/bin/pkexec", "/usr/bin/pacman", "-R", "--noconfirm", a.ID)
		default:
			return fmt.Errorf("неизвестный менеджер")
		}
	case a.managed:
		id := strings.TrimSuffix(a.ID, ".AppImage")
		if !safePackage.MatchString(id) || a.Path != filepath.Join(t.home, "Applications", a.ID) {
			return fmt.Errorf("нестандартный путь AppImage")
		}
		sum, e := fileDigest(a.Path)
		if e != nil || sum != a.build {
			return fmt.Errorf("AppImage изменён")
		}
		var records map[string]receipt
		if e = readJSON(receiptPath(), &records); e != nil {
			return e
		}
		if records[a.Key].Source != "appimage" || records[a.Key].SHA256 != sum {
			return fmt.Errorf("запись об установке изменилась")
		}
		launcher := filepath.Join(t.dataHome(), "applications", "my-fedora-"+id+".desktop")
		owned := launchPath(desktopCommand(smallText(launcher))) == a.Path
		if e = os.Remove(a.Path); e != nil {
			return e
		}
		delete(records, a.Key)
		if e = writeJSON(receiptPath(), records); e != nil {
			return fmt.Errorf("файл удалён, не удалось обновить журнал · %w", e)
		}
		if owned {
			err = os.Remove(launcher)
		}
	default:
		return fmt.Errorf("нет безопасного способа удаления")
	}
	return err
}

func (t target) planChange(c sourceCatalog, a installedCopy, op, dest string) (copyChange, error) {
	if a.Source == "WinGet" {
		return t.winGetChange(a, op)
	}
	if a.Key == ruKey {
		live, err := t.ruInstalled()
		if err != nil {
			return copyChange{}, err
		}
		_, pin := t.ruPackage()
		if live == "" || live != normalizedVersion(a.Version) || op == "update" && !newerRelease(pin.Version, live) || op == "reinstall" && pin.Version != live {
			return copyChange{}, fmt.Errorf("для этой версии RuDesktop нет подходящего проверенного пакета")
		}
		return copyChange{ruWarning + " · rudesktop.ru · " + pin.Version + " · SHA256 " + pin.SHA256, func() error { _, e := t.installRu(live, op == "reinstall"); return e }, func(b installedCopy) bool {
			return b.Source == a.Source && b.ID == a.ID && normalizedVersion(b.Version) == pin.Version
		}}, nil
	}
	move := strings.HasPrefix(op, "switch-")
	if !move {
		dest = a.format()
	}
	if dest == "flatpak" {
		return t.flatChange(c, a, op, move)
	}
	if dest == "appimage" || dest == "rpm" && c.Apps[a.Key]["ghrpm"] != "" {
		return t.artifactChange(c, a, op, dest, move)
	}
	if dest == "rpm" && t.fedora {
		return t.rpmChange(c, a, op, move)
	}
	same := func(b installedCopy) bool { return b.Source == a.Source && b.Scope == a.Scope && b.ID == a.ID }
	if a.Source == "Discord Stable" {
		v, err := latestDiscord()
		if err != nil {
			return copyChange{}, err
		}
		if op == "update" && a.Version != "" && !newerRelease(v, a.Version) {
			return copyChange{}, fmt.Errorf("новых версий Discord нет")
		}
		message := "Официальный обновлятор Discord · " + v
		if op == "reinstall" {
			message = "Переустановка загрузчика и проверка версии через официальный обновлятор Discord · " + v
		}
		return copyChange{message, func() error { _, err := t.installDiscordMode(true, v, op == "reinstall"); return err }, func(b installedCopy) bool { return same(b) && (b.Version == v || newerRelease(b.Version, v)) }}, nil
	}
	src := t.nativeSource()
	if a.aur {
		if src != "pacman" || op != "update" || c.Apps[a.Key]["aur"] != a.ID {
			return copyChange{}, fmt.Errorf("пакет AUR не подтверждён")
		}
		src = "aur"
	}
	if a.Source == "Scoop" {
		src = "scoop"
	}
	if op == "reinstall" {
		var args []string
		switch src {
		case "apt":
			args = []string{"/usr/bin/apt-get", "-y", "--no-remove", "--reinstall", "install", a.ID + "=" + a.Version}
		case "pacman":
			args = []string{"/usr/bin/pacman", "-S", "--noconfirm", a.ID}
		case "zypper":
			args = []string{"/usr/bin/zypper", "--non-interactive", "install", "--force", a.ID + "=" + a.Version}
		default:
			return copyChange{}, fmt.Errorf("переустановка недоступна")
		}
		return copyChange{"Переустановка из системного репозитория · " + a.ID, func() error { _, err := t.run("/usr/bin/pkexec", args...); return err }, func(b installedCopy) bool { return same(b) && b.Version == a.Version }}, nil
	}
	id := a.ID
	if src == "zypper" {
		id = c.Apps[a.Key][src]
	}
	rows, err := t.managerUpdates(c, src, map[string]bool{})
	if err != nil {
		return copyChange{}, err
	}
	for _, item := range rows {
		if item.id != id || item.Current != a.Version {
			continue
		}
		return copyChange{"Обновление · " + item.Next, func() error {
			if src == "aur" {
				return item.custom()
			}
			if src == "scoop" {
				_, e := scoop(t.run, "update", id)
				return e
			}
			_, e := nativeInstall(t.run, src, a.ID, true)
			return e
		}, func(b installedCopy) bool { return same(b) && b.Version == item.Next }}, nil
	}
	return copyChange{}, fmt.Errorf("нет подтверждённого обновления для этой копии")
}

func (t target) flatChange(c sourceCatalog, a installedCopy, op string, move bool) (copyChange, error) {
	scope, ref := a.scopeFlag(), a.ID
	if move {
		scope = "--user"
		ref = c.Apps[a.Key]["flatpak"] + "/" + t.linuxArch() + "/stable"
	}
	if t.linuxArch() == "" || !strings.HasSuffix(ref, "/stable") {
		return copyChange{}, fmt.Errorf("неподдерживаемая ветка или архитектура")
	}
	ok, err := flathubRemote(t.run, scope)
	if err != nil {
		return copyChange{}, err
	}
	addRemote := !ok && move
	if !ok && !addRemote {
		return copyChange{}, fmt.Errorf("сначала подключите Flathub в нужной области установки · %s", scope)
	}
	commit := func(query runner, source string) (string, error) {
		raw, e := query("flatpak", "remote-info", source, "--show-commit", "flathub", "app/"+ref)
		if e != nil {
			return "", e
		}
		sum := strings.TrimSpace(raw)
		if !backupID.MatchString(sum) {
			return "", fmt.Errorf("не удалось подтвердить сборку Flathub")
		}
		return sum, nil
	}
	var want string
	if addRemote {
		err = withFlathub(t.run, func(query runner, source string) error {
			var queryErr error
			want, queryErr = commit(query, source)
			return queryErr
		})
	} else {
		want, err = commit(t.run, scope)
	}
	if err != nil {
		return copyChange{}, err
	}
	if op == "update" && len(a.build) >= 12 && strings.HasPrefix(want, a.build) {
		return copyChange{}, fmt.Errorf("уже установлена актуальная сборка")
	}
	args := []string{"install", scope, "--app", "--noninteractive"}
	if op == "update" {
		args = []string{"update", scope, "--noninteractive", "--commit=" + want, "app/" + ref}
	} else {
		if !move {
			args = append(args, "--reinstall")
		}
		args = append(args, "flathub", "app/"+ref)
	}
	description := "Flathub · " + ref + " · " + scope + " · сборка " + want[:12]
	if addRemote {
		description = "Подключить Flathub для текущего пользователя. " + description
	}
	return copyChange{description, func() error {
		if addRemote {
			if e := ensureFlathub(t.run); e != nil {
				return e
			}
		}
		ok, e := flathubRemote(t.run, scope)
		if e != nil || !ok {
			return fmt.Errorf("источник Flathub изменился")
		}
		next, e := commit(t.run, scope)
		if e != nil || next != want {
			return fmt.Errorf("сборка Flathub изменилась, повторите проверку")
		}
		_, e = t.run("flatpak", args...)
		return e
	}, func(b installedCopy) bool {
		return b.Source == "Flatpak · flathub" && b.scopeFlag() == scope && b.ID == ref && len(b.build) >= 12 && strings.HasPrefix(want, b.build)
	}}, nil
}

func (t target) rpmChange(c sourceCatalog, a installedCopy, op string, move bool) (copyChange, error) {
	name := c.Apps[a.Key]["rpm"]
	if name == "" {
		name, _, _ = strings.Cut(a.ID, "."+t.linuxArch())
	}
	arch := t.linuxArch()
	if !move {
		idx := strings.LastIndex(a.ID, ".")
		if idx < 1 {
			return copyChange{}, fmt.Errorf("нет архитектуры RPM")
		}
		name, arch = a.ID[:idx], a.ID[idx+1:]
	}
	mode, query := "install", "--available"
	if op == "update" {
		mode, query = "upgrade", "--upgrades"
	}
	if op == "reinstall" {
		mode = "reinstall"
	}
	if !safePackage.MatchString(name) || !safePackage.MatchString(arch) {
		return copyChange{}, fmt.Errorf("неизвестный пакет RPM")
	}
	arches := arch
	if move {
		arches += ",noarch"
	}
	args := []string{"-q", "repoquery", query, "--arch=" + arches}
	// The installed build can still be in fedora even if updates has a newer one.
	if op != "reinstall" {
		args = append(args, "--latest-limit=1")
	}
	out, err := t.run("dnf5", append(args, "--queryformat", "%{name}\t%{arch}\t%{evr}\n", name)...)
	if err != nil {
		return copyChange{}, err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] != name || f[1] != arch && !(move && f[1] == "noarch") || f[2] == "" || strings.ContainsAny(f[2], " *?[]/") {
			continue
		}
		if op == "reinstall" && f[2] != a.Version || op == "update" && f[2] == a.Version {
			continue
		}
		id := name + "." + f[1]
		spec := name + "-" + f[2] + "." + f[1]
		return copyChange{"DNF5 · " + spec, func() error { _, err := t.run("/usr/bin/pkexec", "/usr/bin/dnf5", "-y", mode, spec); return err }, func(b installedCopy) bool { return b.Source == "RPM" && b.ID == id && b.Version == f[2] }}, nil
	}
	return copyChange{}, fmt.Errorf("в подключённых репозиториях нет подходящей версии %s", name)
}

func (t target) artifactChange(c sourceCatalog, a installedCopy, op, dest string, move bool) (copyChange, error) {
	src := dest
	if dest == "rpm" {
		src = "ghrpm"
	}
	id := c.Apps[a.Key][src]
	if !safePackage.MatchString(id) {
		return copyChange{}, fmt.Errorf("нет сборки для этой платформы")
	}
	pin := c.Pins[a.Key][t.arch][src]
	if releaseRepos[a.Key] != "" {
		var err error
		pin, err = releaseCache{}.latest(a.Key, t.arch, src)
		if err != nil {
			return copyChange{}, err
		}
		c.remember(a.Key, t.arch, src, pin)
	}
	if pin.URL == "" || pin.SHA256 == "" {
		return copyChange{}, fmt.Errorf("нет проверенного выпуска")
	}
	current := normalizedVersion(a.Version)
	if !move {
		if op == "update" && (!newerRelease(pin.Version, current) || a.Key == dshKey && strings.Contains(pin.Version, "-rc.") && !strings.Contains(current, "-rc.")) {
			return copyChange{}, fmt.Errorf("нет подходящей новой версии")
		}
		if op == "reinstall" && pin.Version != current {
			return copyChange{}, fmt.Errorf("точная версия не доступна для переустановки")
		}
	}
	summary := sourceNames[src] + " · " + id + " · " + pin.Version + " · SHA256 " + pin.SHA256
	if a.Key == dshKey {
		summary += " · сборка сообщества без подписи"
	}
	if src == "ghrpm" {
		if !move {
			if a.ID != id+"."+t.linuxArch() {
				return copyChange{}, fmt.Errorf("архитектура установленного пакета отличается")
			}
			origin, e := t.run("rpm", "-q", "--qf", "%{URL}", a.ID)
			if e != nil || strings.TrimSuffix(strings.TrimSpace(origin), "/") != "https://github.com/"+releaseRepos[a.Key] {
				return copyChange{}, fmt.Errorf("источник установленного RPM не подтверждён")
			}
		}
		return copyChange{summary, func() error {
			_, err := t.installReleaseMode(a.Key, src, "--system", pin, !move, op == "reinstall")
			return err
		}, func(b installedCopy) bool {
			return b.Source == "RPM" && b.ID == id+"."+t.linuxArch() && normalizedVersion(b.Version) == pin.Version
		}}, nil
	}
	path := filepath.Join(t.home, "Applications", id+".AppImage")
	if !move && path != a.Path {
		return copyChange{}, fmt.Errorf("неверный путь AppImage")
	}
	return copyChange{summary, func() error {
		launcher := filepath.Join(t.dataHome(), "applications", "my-fedora-"+id+".desktop")
		if _, e := os.Lstat(launcher); !os.IsNotExist(e) && (move || launchPath(desktopCommand(smallText(launcher))) != path) {
			return fmt.Errorf("ярлык AppImage уже занят или изменён")
		}
		if !move {
			sum, e := fileDigest(path)
			if e != nil || sum != a.build {
				return fmt.Errorf("AppImage изменился")
			}
		}
		_, err := directInstall(t, c, a.Key, "appimage", !move)
		return err
	}, func(b installedCopy) bool {
		return b.managed && b.Path == path && b.build == pin.SHA256 && b.Version == pin.Version
	}}, nil
}
