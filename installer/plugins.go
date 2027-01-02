package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (t target) code(args ...string) (string, error) {
	if t.platform == "windows" {
		// Only fixed switches and extension names from the embedded catalog.
		return t.run("cmd.exe", append([]string{"/d", "/c", "code"}, args...)...)
	}
	if !t.has("code") && t.has("flatpak") {
		return t.run("flatpak", append([]string{"run", "com.visualstudio.code"}, args...)...)
	}
	return t.run("code", args...)
}

func (t target) plugins(p *favoritePlan, r recipes, parent string, ids []string, name string, labels map[string]string) {
	if len(ids) == 0 {
		return
	}
	var extensions []string
	type piPlugin struct {
		ID      string
		Enabled bool
	}
	var registry []piPlugin
	var profile dshProfile
	var dsh string
	var problem string
	switch parent {
	case "rpm:code":
		if t.has("code") || t.hasFlatCode() {
			if out, err := t.code("--list-extensions"); err == nil {
				extensions = strings.Fields(strings.ToLower(out))
			}
		}
	case "rpm:pi-desktop":
		raw, err := os.ReadFile(filepath.Join(t.home, ".pi-desktop", "plugins", "registry.json"))
		if (err != nil && !os.IsNotExist(err)) || (err == nil && json.Unmarshal(raw, &registry) != nil) {
			problem = "Не удалось прочитать список плагинов PI Desktop"
		}
	case "rpm:deepseek-harness":
		var err error
		profile, err = t.readDSH()
		if err == nil {
			_, dsh, err = t.dshCLI()
		}
		if err != nil {
			problem = err.Error()
		} else if profile.DSH.Profile.Bundles == nil {
			problem = "Нужен профиль desktop. Запустите DSH Desktop один раз, полностью закройте и повторите проверку."
		}
	}
	for _, id := range ids {
		title := name + " · " + labels[id]
		if problem != "" {
			p.add(title, problem, nil)
			continue
		}
		switch parent {
		case "rpm:code":
			if slices.Contains(extensions, id) {
				p.installed(title)
				continue
			}
			p.add(title, "VS Code Marketplace · "+id, func() (string, error) {
				if !t.has("code") && !t.hasFlatCode() {
					return "", fmt.Errorf("запустите My Fedora снова после установки VS Code и добавления code в PATH")
				}
				if _, err := t.code("--install-extension", id); err != nil {
					return "", err
				}
				out, err := t.code("--list-extensions")
				if err != nil {
					return "", err
				}
				if !slices.Contains(strings.Fields(strings.ToLower(out)), id) {
					return "", fmt.Errorf("VS Code не подтвердил установку")
				}
				return "Расширение установлено", nil
			})
		case "rpm:pi-desktop":
			index := slices.IndexFunc(registry, func(item piPlugin) bool { return item.ID == id })
			if index >= 0 {
				if registry[index].Enabled {
					p.installed(title)
				} else {
					p.add(title, "Уже установлен, но выключен. Включите в PI Desktop.", nil)
				}
				continue
			}
			pin := r.PI[id]
			p.add(title, "Скачать .piplug "+pin.Version+" · SHA256 · разрешения подтвердите в PI Desktop", func() (string, error) { return preparePI(t.home, id, pin) })
		case "rpm:deepseek-harness":
			if slices.Contains(profile.DSH.Profile.Bundles, id) {
				if err := t.checkDSHPlugin(id, dsh, r.DSH[id], false); err != nil {
					p.add(title, "Уже добавлен · "+err.Error(), nil)
				} else {
					p.installed(title)
				}
				continue
			}
			if _, exists := profile.Dependencies[id]; exists {
				p.add(title, "Плагин отключён. Состояние оставлено без изменений.", nil)
				continue
			}
			pin := r.DSH[id]
			if pin == "" {
				p.add(title, r.DSHManual[id]+" Проверьте совместимость в DSH Desktop · "+id, nil)
				continue
			}
			if dsh != dshTested {
				p.add(title, "Для DSH "+dsh+" совместимость не подтверждена. Проверенная версия · "+dshTested, nil)
				continue
			}
			p.add(title, "Закройте DSH Desktop · профиль desktop · "+id+"@"+pin+" · DSH "+dsh, func() (string, error) { return t.addDSH(id, pin, dsh) })
		}
	}
}

func (t target) hasFlatCode() bool {
	if t.platform != "linux" || !t.has("flatpak") {
		return false
	}
	flat, err := installedFlatpaks(t.run)
	return err == nil && flat["com.visualstudio.code"]
}
