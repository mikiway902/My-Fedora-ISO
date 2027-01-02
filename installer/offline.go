package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// No arbitrary directories, URLs or package specifications in the offline API.
// Manifest data must match a fresh inspection of the files and the catalog.
type offlineOption struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Source  string `json:"source"`
	Version string `json:"version,omitempty"`
}
type offlinePart struct{ File, SHA256, Name, Version, Arch string }
type offlineSet struct {
	Format, OS, Arch string
	Keys             []string
	Files            []offlinePart
}

var offlineID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[a-f0-9]{8}$`)
var rpmFile = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_~-]*\.rpm$`)
var offlineRPM = map[string]string{"rpm:tree": "tree", "rpm:jq": "jq", "rpm:7zip": "7zip", "cli:ripgrep": "ripgrep"}

func (t target) offlineRoot() string { return filepath.Join(t.home, "My Fedora", "Offline") }
func (t target) offlineOptions(c sourceCatalog) []offlineOption {
	var list []offlineOption
	if t.platform != "linux" || t.linuxArch() == "" || !filepath.IsAbs(t.home) {
		return list
	}
	for _, key := range []string{"extra:localsend", "extra:keepassxc", "extra:obsidian"} {
		if a := c.Pins[key][t.arch]["appimage"]; a.URL != "" {
			list = append(list, offlineOption{key, c.Titles[key], "AppImage · GitHub", a.Version})
		}
	}
	if t.fedora && t.has("rpmkeys") && t.has("rpm") && strings.Contains("\n"+smallText("/etc/os-release")+"\n", "\nVERSION_ID=45\n") {
		for _, k := range []string{"rpm:tree", "rpm:jq", "rpm:7zip", "cli:ripgrep"} {
			list = append(list, offlineOption{k, c.Titles[k], "Fedora 45 · RPM с зависимостями", ""})
		}
	}
	return list
}
func (t target) validateOffline(c sourceCatalog, keys []string) ([]string, error) {
	available := t.offlineOptions(c)
	if len(keys) == 0 || len(keys) > len(available) {
		return nil, fmt.Errorf("проверьте выбор программ")
	}
	var names []string
	for i, k := range keys {
		if slices.Contains(keys[:i], k) || !slices.ContainsFunc(available, func(o offlineOption) bool { return o.Key == k }) {
			return nil, fmt.Errorf("неизвестная программа, повтор или другая система")
		}
		if name := offlineRPM[k]; name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}
func (t target) inspectRPMs(dir string, names []string) ([]offlinePart, error) {
	if len(names) == 0 {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".rpm") {
			continue
		}
		if !rpmFile.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("неверное имя или тип файла RPM")
		}
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	if len(paths) == 0 || len(paths) > 256 {
		return nil, fmt.Errorf("неверный состав набора RPM")
	}
	if _, err := t.run("rpmkeys", append([]string{"--checksig", "--define", "_pkgverify_level signature"}, paths...)...); err != nil {
		return nil, fmt.Errorf("не удалось подтвердить подписи RPM · %w", err)
	}
	const format = "%{NAME}\t%{EVR}\t%{ARCH}\t%{VENDOR}\t%{RSAHEADER:pgpsig}\n"
	raw, err := t.run("rpm", append([]string{"-qp", "--qf", format}, paths...)...)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(lines) != len(paths) {
		return nil, fmt.Errorf("не удалось сверить состав RPM")
	}
	found := map[string]bool{}
	var parts []offlinePart
	for i, line := range lines {
		f := strings.Split(line, "\t")
		// Fedora 45 release key. Don't accept arbitrary locally trusted repos.
		if len(f) != 5 || !safePackage.MatchString(f[0]) || !safePackage.MatchString(f[1]) || f[2] != t.linuxArch() && f[2] != "noarch" || f[3] != "Fedora Project" || !strings.HasSuffix(strings.ToLower(f[4]), "655a4b02f577861e") || found[f[0]] {
			return nil, fmt.Errorf("не подтверждены версия, источник или архитектура %s", filepath.Base(paths[i]))
		}
		sum, e := fileDigest(paths[i])
		if e != nil {
			return nil, e
		}
		found[f[0]] = true
		parts = append(parts, offlinePart{filepath.Base(paths[i]), sum, f[0], f[1], f[2]})
	}
	for _, name := range names {
		if !found[name] {
			return nil, fmt.Errorf("нет основного пакета %s", name)
		}
	}
	return parts, nil
}
func (t target) inspectSet(dir string, c sourceCatalog, keys []string) (offlineSet, error) {
	m := offlineSet{Format: "my-fedora-offline-v1", OS: t.platform, Arch: t.arch, Keys: keys}
	names, err := t.validateOffline(c, keys)
	if err != nil {
		return m, err
	}
	if m.Files, err = t.inspectRPMs(dir, names); err != nil {
		return m, err
	}
	for _, key := range keys {
		if offlineRPM[key] != "" {
			continue
		}
		a := c.Pins[key][t.arch]["appimage"]
		id := c.Apps[key]["appimage"]
		name := id + ".AppImage"
		if sum, e := fileDigest(filepath.Join(dir, name)); e != nil || sum != a.SHA256 {
			return m, fmt.Errorf("не совпала SHA256 · %s", name)
		}
		m.Files = append(m.Files, offlinePart{name, a.SHA256, id, a.Version, t.arch})
	}
	return m, nil
}
func (t target) buildOffline(c sourceCatalog, keys []string) (string, error) {
	names, err := t.validateOffline(c, keys)
	if err != nil {
		return "", err
	}
	root := t.offlineRoot()
	if real, e := filepath.EvalSymlinks(t.home); e != nil || real != t.home {
		return "", fmt.Errorf("путь домашнего каталога изменился")
	}
	if info, e := os.Lstat(filepath.Dir(root)); e == nil && !info.IsDir() {
		return "", fmt.Errorf("используйте обычный каталог %s", filepath.Dir(root))
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	if real, e := filepath.EvalSymlinks(root); e != nil || real != root {
		return "", fmt.Errorf("используйте обычный каталог %s", root)
	}
	dir, err := os.MkdirTemp(root, ".partial-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if len(names) > 0 {
		args := []string{"-q", "--repo=fedora,updates", "--setopt=install_weak_deps=False", "download", "--arch=" + t.linuxArch(), "--resolve", "--alldeps", "--together", "--destdir=" + dir}
		if _, err = t.run("dnf5", append(args, names...)...); err != nil {
			return "", err
		}
	}
	for _, k := range keys {
		if offlineRPM[k] != "" {
			continue
		}
		if err = download(c.Pins[k][t.arch]["appimage"], filepath.Join(dir, c.Apps[k]["appimage"]+".AppImage")); err != nil {
			return "", err
		}
	}
	m, err := t.inspectSet(dir, c, keys)
	if err != nil {
		return "", err
	}
	if err = writeJSON(filepath.Join(dir, "manifest.json"), m); err != nil {
		return "", err
	}
	var tag [4]byte
	if _, err = rand.Read(tag[:]); err != nil {
		return "", err
	}
	dest := filepath.Join(root, time.Now().Format("20060102-150405-")+hex.EncodeToString(tag[:]))
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return "", fmt.Errorf("папка набора уже существует")
	}
	if err = os.Rename(dir, dest); err != nil {
		return "", err
	}
	return fmt.Sprintf("Готово · файлов %d · %s", len(m.Files), dest), nil
}
func (t target) readSet(c sourceCatalog, id string) (offlineSet, string, error) {
	dir := filepath.Join(t.offlineRoot(), id)
	var m offlineSet
	if !offlineID.MatchString(id) || !filepath.IsAbs(t.home) {
		return m, "", fmt.Errorf("неизвестный набор")
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return m, "", fmt.Errorf("папка набора недоступна")
	}
	manifest := filepath.Join(dir, "manifest.json")
	if info, e := os.Lstat(manifest); e != nil || !info.Mode().IsRegular() {
		return m, "", fmt.Errorf("манифест недоступен")
	}
	raw := smallText(manifest)
	if json.Unmarshal([]byte(raw), &m) != nil || m.OS != t.platform || m.Arch != t.arch || m.Format != "my-fedora-offline-v1" {
		return m, "", fmt.Errorf("повреждён манифест или не подходит система")
	}
	checked, err := t.inspectSet(dir, c, m.Keys)
	if err != nil {
		return m, "", err
	}
	if !slices.Equal(checked.Files, m.Files) {
		return m, "", fmt.Errorf("файлы набора не совпадают с манифестом")
	}
	return m, digest([]byte(raw)), nil
}
func verifiedFile(src, dest, hash string) error {
	if info, e := os.Lstat(src); e != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("неверный тип файла")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = verifyCopy(out, in, hash)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(dest)
		if err != nil {
			return err
		}
		return closeErr
	}
	return nil
}
func (t target) offlineRPMInstall(dir string, m offlineSet, missing []string) error {
	_, err := temporary(func(stage string) (string, error) {
		var files, specs []string
		want := map[string]string{}
		for _, part := range m.Files {
			if !strings.HasSuffix(part.File, ".rpm") {
				continue
			}
			dest := filepath.Join(stage, part.File)
			if err := verifiedFile(filepath.Join(dir, part.File), dest, part.SHA256); err != nil {
				return "", err
			}
			if slices.Contains(missing, part.Name) {
				files = append(files, dest)
				want[part.Name] = part.Version
				specs = append(specs, part.Name+"-"+part.Version+"."+part.Arch)
			}
		}
		if len(files) != len(missing) {
			return "", fmt.Errorf("пакеты не найдены")
		}
		if _, e := t.inspectRPMs(stage, missing); e != nil {
			return "", e
		}
		args := []string{"/usr/bin/dnf5", "-y", "--setopt=install_weak_deps=False", "--setopt=localpkg_gpgcheck=1"}
		// Never install the whole dependency closure as explicit packages.
		// Generate local metadata from the verified files only, not from
		// untrusted repository metadata included on a transferred drive.
		if t.has("createrepo_c") {
			if _, e := t.run("createrepo_c", "--quiet", stage); e != nil {
				return "", e
			}
			args = append(args, "--repofrompath=my-fedora-offline,file://"+stage, "--repo=my-fedora-offline", "--setopt=my-fedora-offline.gpgcheck=1", "--refresh", "install")
			args = append(args, specs...)
		} else {
			// Base systems may already satisfy all required dependencies.
			args = append(args, "--disable-repo=*", "install")
			args = append(args, files...)
		}
		if _, e := t.run("/usr/bin/pkexec", args...); e != nil {
			return "", e
		}
		installed, e := rpmVersions(t.run)
		if e != nil {
			return "", e
		}
		for name, v := range want {
			if installed[name] != v {
				return "", fmt.Errorf("не подтверждена версия %s", name)
			}
		}
		return "", nil
	})
	return err
}

func (t target) offlineMissing(c sourceCatalog, m offlineSet) ([]string, []string, error) {
	resolver := newResolver(t, c, sourcePrefs{}, nil)
	var rpms, images []string
	for _, k := range m.Keys {
		exists, err := resolver.existing(k)
		if err != nil {
			return nil, nil, err
		}
		if exists != "" {
			continue
		}
		if n := offlineRPM[k]; n != "" {
			rpms = append(rpms, n)
		} else {
			images = append(images, k)
		}
	}
	return rpms, images, nil
}
func (t target) offlinePlan(c sourceCatalog, id string, keys []string) (*copyPlan, error) {
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	plan := &copyPlan{Token: hex.EncodeToString(nonce[:]), expires: time.Now().Add(10 * time.Minute), event: historyEntry{Source: "Локальный набор", Title: "Офлайн-набор", Action: "Подготовка"}}
	if id != "" && len(keys) != 0 {
		return nil, fmt.Errorf("выберите одну операцию с набором")
	}
	if id == "" {
		if _, err := t.validateOffline(c, keys); err != nil {
			return nil, err
		}
		for _, k := range keys {
			plan.Steps = append(plan.Steps, c.Titles[k])
		}
		plan.Steps = append(plan.Steps, "Скачать проверенные файлы в новую папку внутри "+t.offlineRoot()+". Установка программ сейчас не выполняется.")
		plan.execute = func() (string, error) { return t.buildOffline(c, keys) }
		return plan, nil
	}
	m, hash, err := t.readSet(c, id)
	if err != nil {
		return nil, err
	}
	rpms, images, err := t.offlineMissing(c, m)
	if err != nil {
		return nil, err
	}
	plan.event.Action = "Установка"
	plan.Steps = append(plan.Steps, fmt.Sprintf("Проверены манифест и SHA256 · %d файлов · %s", len(m.Files), m.Arch))
	for _, k := range m.Keys {
		status := "Уже установлено · пропускаем"
		for _, part := range m.Files {
			if part.Name == offlineRPM[k] && slices.Contains(rpms, part.Name) {
				status = "RPM · " + part.Version
			}
			if part.Name == c.Apps[k]["appimage"] && slices.Contains(images, k) {
				status = "AppImage · " + part.Version
			}
		}
		plan.Steps = append(plan.Steps, c.Titles[k]+" · "+status)
	}
	if len(rpms) > 0 {
		plan.Steps = append(plan.Steps, "DNF5 установит выбранные RPM из локальных файлов с проверкой подписей. Потребуется подтверждение Polkit.")
		if t.has("createrepo_c") {
			plan.Steps = append(plan.Steps, "Недостающие зависимости DNF возьмёт из набора.")
		} else {
			plan.Steps = append(plan.Steps, "Для разрешения недостающих зависимостей требуется createrepo_c. Если они уже установлены, достаточно DNF5.")
		}
	}
	if len(images) > 0 {
		plan.Steps = append(plan.Steps, "Добавить AppImage в ~/Applications и ярлыки в меню. Для запуска некоторых программ может потребоваться FUSE.")
	}
	if len(rpms)+len(images) == 0 {
		plan.Token = ""
		return plan, nil
	}
	plan.execute = func() (string, error) {
		verified, sum, e := t.readSet(c, id)
		if e != nil || hash != sum {
			return "", fmt.Errorf("набор изменился, повторите проверку")
		}
		pkg, img, e := t.offlineMissing(c, verified)
		if e != nil || !slices.Equal(pkg, rpms) || !slices.Equal(img, images) {
			return "", fmt.Errorf("состав установленных программ изменился")
		}
		dir := filepath.Join(t.offlineRoot(), id)
		if len(pkg) > 0 {
			if err := t.offlineRPMInstall(dir, verified, pkg); err != nil {
				return "", err
			}
		}
		for _, k := range img {
			name := c.Apps[k]["appimage"] + ".AppImage"
			if _, err := t.writeAppImage(c, k, false, func(a artifact, path string) error {
				return verifiedFile(filepath.Join(dir, name), path, a.SHA256)
			}); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("Установлено из локального набора · %d", len(pkg)+len(img)), nil
	}
	return plan, nil
}
func (s *session) offlineAPI(w http.ResponseWriter, r *http.Request, endpoint string) {
	if s.desktop == nil {
		http.Error(w, "busy", 409)
		return
	}
	t := host(s.run)
	w.Header().Set("Content-Type", "application/json")
	out := json.NewEncoder(w)
	fail := func(err error) { out.Encode(map[string]string{"error": err.Error()}) }
	c, err := sourcesFor(t)
	if err != nil {
		fail(err)
		return
	}
	if endpoint == "offline-list" {
		var sets []string
		entries, e := os.ReadDir(t.offlineRoot())
		if e != nil && !os.IsNotExist(e) {
			fail(e)
			return
		}
		for _, entry := range entries {
			if entry.IsDir() && offlineID.MatchString(entry.Name()) {
				sets = append(sets, entry.Name())
			}
		}
		slices.Reverse(sets)
		out.Encode(map[string]any{"items": t.offlineOptions(c), "sets": sets, "root": t.offlineRoot(), "arch": t.arch})
		return
	}
	if !s.busy.TryLock() {
		http.Error(w, "busy", http.StatusConflict)
		return
	}
	defer s.busy.Unlock()
	s.copyPlan = nil
	var req struct {
		ID   string
		Keys []string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		http.Error(w, "invalid", 400)
		return
	}
	plan, e := t.offlinePlan(c, req.ID, req.Keys)
	if e != nil {
		fail(e)
		return
	}
	if plan.execute != nil {
		s.copyPlan = plan
	}
	out.Encode(plan)
}
