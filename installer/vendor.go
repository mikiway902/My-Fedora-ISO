package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const ruKey = "rpm:rudesktop"
const ruWarning = "RuDesktop · удалённый доступ · пакет может установить системную службу. Проверьте права доступа. Подпись издателя не подтверждена."

func (t target) ruPackage() (string, artifact) {
	const base = "https://rudesktop.ru/download/rudesktop-3.1.589-"
	const v = "3.1.589"
	if t.platform != "linux" {
		return "", artifact{}
	}
	switch t.nativeSource() + ":" + t.arch {
	case "rpm:amd64":
		return "ghrpm", artifact{base + "x86_64.rpm", "048dbc50b90862a2eeffe0ae7216732233632f912ba0176615fdc4841160ece9", v}
	case "rpm:arm64":
		return "ghrpm", artifact{base + "aarch64.rpm", "33fb25339c2d3e4fbd837b31ccc626c84db21b33d52dced43c39c273a7edd475", v}
	case "apt:amd64":
		return "ghdeb", artifact{base + "amd64.deb", "67af9b73b709480adf2ff666a80b2e4e9afa8383cfadf7a60666b41952b88fc9", v}
	case "apt:arm64":
		return "ghdeb", artifact{base + "arm64.deb", "e4777a5893d40f0471e43ffd1e97508cd319fb2ec4eb94016c2daf7bbed2379e", v}
	}
	return "", artifact{}
}
func (t target) ruInstalled() (string, error) {
	manager := t.nativeSource()
	src, pin := t.ruPackage()
	if src == "" || pin.URL == "" || !t.has("pkexec") || manager == "apt" && (!t.has("dpkg-deb") || !t.has("apt-get") || !t.has("dpkg-query")) || manager == "rpm" && !t.has("rpm") {
		return "", fmt.Errorf("для RuDesktop нужны Fedora с DNF5 или Debian/Ubuntu с APT и Polkit")
	}
	inv, err := t.inventory(manager, sourceCatalog{})
	if err != nil {
		return "", err
	}
	if inv["rudesktop"] == "" {
		return "", nil
	}
	args := []string{"rpm", "-ql", "rudesktop"}
	if manager == "apt" {
		args = []string{"dpkg-query", "-L", "rudesktop"}
	}
	files, err := t.run(args[0], args[1:]...)
	if err != nil || !slices.Contains(strings.Split(files, "\n"), "/usr/bin/rudesktop") {
		return "", fmt.Errorf("не удалось подтвердить клиент RuDesktop")
	}
	v := normalizedVersion(inv["rudesktop"])
	if !stableVersion.MatchString(v) {
		return "", fmt.Errorf("версия клиента RuDesktop не распознана")
	}
	return v, nil
}
func (t target) installRu(previous string, reinstall bool) (string, error) {
	live, err := t.ruInstalled()
	if err != nil {
		return "", err
	}
	if previous != live {
		return "", fmt.Errorf("версия RuDesktop изменилась, повторите проверку")
	}
	src, pin := t.ruPackage()
	if live != "" && !(reinstall && live == pin.Version || !reinstall && newerRelease(pin.Version, live)) {
		return "", fmt.Errorf("подходящего пакета RuDesktop нет")
	}
	return t.installReleaseMode(ruKey, src, "--system", pin, live != "", reinstall)
}
func (t target) ruUpdate() ([]component, error) {
	_, pin := t.ruPackage()
	if pin.URL == "" || !t.has("pkexec") {
		return nil, nil
	}
	version, err := t.ruInstalled()
	if err != nil || version == "" || !newerRelease(pin.Version, version) {
		return nil, err
	}
	return []component{{Title: "RuDesktop", Key: "vendor:rudesktop:" + pin.SHA256, Current: version, Next: pin.Version, Source: "rudesktop.ru · SHA256 · " + ruWarning, id: "rudesktop", manager: "direct", custom: func() error { _, err := t.installRu(version, false); return err }}}, nil
}

type gnomeMeta struct {
	UUID    string   `json:"uuid"`
	Shell   []string `json:"shell-version"`
	Version int      `json:"version"`
}

var extensionPins = map[string]artifact{
	"quick-settings-audio-panel@rayzeq.github.io": {"https://extensions.gnome.org/download-extension/quick-settings-audio-panel@rayzeq.github.io.shell-extension.zip?version_tag=79550", "13e96e3deb4ae6e4616e7644f7448968358fafb27e14313ef9a068f5da2210d1", "108"},
	"ResourceBuzzLite@hridoybuzz.dev":             {"https://extensions.gnome.org/download-extension/ResourceBuzzLite@hridoybuzz.dev.shell-extension.zip?version_tag=72562", "b8beba9148cfd7b81f61ffaf8139efcda14c469ceb6a3d88c297872612718265", "3"},
}

func (t target) shellVersion() (string, error) {
	if t.platform == "linux" && t.gnome && t.has("gnome-shell") {
		if version, err := t.run("gnome-shell", "--version"); err == nil {
			fields := strings.Fields(version)
			if len(fields) != 0 {
				v, _, _ := strings.Cut(fields[len(fields)-1], ".")
				if _, err := strconv.Atoi(v); err == nil {
					return v, nil
				}
			}
		}
	}
	return "", fmt.Errorf("не удалось подтвердить версию GNOME Shell")
}
func checkGnomeMeta(raw []byte, id, shell, version string) error {
	var m gnomeMeta
	if json.Unmarshal(raw, &m) != nil || m.UUID != id || version != "" && strconv.Itoa(m.Version) != version {
		return fmt.Errorf("идентификатор или версия расширения не совпадают")
	}
	if !slices.Contains(m.Shell, shell) {
		return fmt.Errorf("GNOME %s не указан в списке совместимости. Поддерживаются версии %s", shell, strings.Join(m.Shell, ", "))
	}
	return nil
}
func verifyExtensionZip(file, id, shell string, a artifact) error {
	archive, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer archive.Close()
	var metadata []byte
	var size uint64
	for _, f := range archive.File {
		name := strings.TrimPrefix(f.Name, "./")
		size += f.UncompressedSize64
		if !filepath.IsLocal(name) || strings.Contains(name, "\\") || f.Mode()&os.ModeSymlink != 0 || size > 32<<20 {
			return fmt.Errorf("неподдерживаемая структура архива GNOME")
		}
		if name != "metadata.json" {
			continue
		}
		if metadata != nil || f.UncompressedSize64 > 64<<10 {
			return fmt.Errorf("повреждены метаданные GNOME")
		}
		r, e := f.Open()
		if e != nil {
			return e
		}
		metadata, e = io.ReadAll(io.LimitReader(r, 65537))
		r.Close()
		if e != nil {
			return e
		}
	}
	return checkGnomeMeta(metadata, id, shell, a.Version)
}
func (t target) planExtension(p *favoritePlan, title, id string) {
	dest := filepath.Join(t.dataHome(), "gnome-shell/extensions", id)
	version, err := t.shellVersion()
	if raw, readErr := os.ReadFile(filepath.Join(dest, "metadata.json")); readErr == nil {
		if err == nil {
			err = checkGnomeMeta(raw, id, version, "")
		}
		if err != nil {
			p.add(title, "Уже установлено, оставлено без изменений · "+err.Error(), nil)
		} else {
			p.installed(title)
		}
		return
	}
	if err != nil {
		p.add(title, err.Error(), nil)
		return
	}
	a, online := extensionPins[id]
	detail := "GNOME " + version + " · из снимка · без перезаписи"
	if online {
		allowed := []string{"51"}
		if a.Version == "3" {
			allowed = []string{"45", "46", "47", "48", "49", "50"}
		}
		if !slices.Contains(allowed, version) {
			p.add(title, "Нет проверенной версии для GNOME "+version+". Поддерживаются "+strings.Join(allowed, ", "), nil)
			return
		}
		detail = "extensions.gnome.org · версия " + a.Version + " · GNOME " + version + " · SHA256 · без перезаписи"
	} else {
		raw, e := assets.ReadFile("data/extensions/" + id + "/metadata.json")
		if e != nil {
			p.add(title, "В этой сборке нет расширения", nil)
			return
		}
		if err = checkGnomeMeta(raw, id, version, ""); err != nil {
			p.add(title, err.Error(), nil)
			return
		}
	}
	p.add(title, detail, func() (string, error) {
		if v, e := t.shellVersion(); e != nil || v != version {
			return "", fmt.Errorf("версия GNOME изменилась")
		}
		if _, e := os.Lstat(dest); !os.IsNotExist(e) {
			return "", fmt.Errorf("каталог расширения уже существует")
		}
		if !online {
			return installExtension(id, t.run)
		}
		return temporary(func(dir string) (string, error) {
			file := filepath.Join(dir, "extension.zip")
			if e := download(a, file); e != nil {
				return "", e
			}
			if e := verifyExtensionZip(file, id, version, a); e != nil {
				return "", e
			}
			if _, e := t.run("gnome-extensions", "install", file); e != nil {
				return "", e
			}
			raw, e := os.ReadFile(filepath.Join(dest, "metadata.json"))
			if e != nil {
				return "", fmt.Errorf("GNOME не подтвердил установку расширения")
			}
			if e = checkGnomeMeta(raw, id, version, a.Version); e != nil {
				return "", e
			}
			return "Проверено · включите расширение после повторного входа в GNOME", nil
		})
	})
}
