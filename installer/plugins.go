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
	var profile struct {
		Dependencies map[string]string
		DSH          struct{ Profile struct{ Bundles []string } }
	}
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
		root := os.Getenv("DSH_HOME")
		if root == "" {
			root = filepath.Join(t.home, ".dsh")
		}
		raw, err := os.ReadFile(filepath.Join(root, "profiles", "desktop", "package.json"))
		dsh = "/opt/DeepSeek Harness/resources/runtime/cli/bin/dsh"
		if t.platform != "linux" || !t.has(dsh) {
			dsh = "dsh"
		}
		if !t.has(dsh) || err != nil || json.Unmarshal(raw, &profile) != nil || len(profile.DSH.Profile.Bundles) == 0 {
			problem = "Нужен DSH CLI и профиль desktop. Запустите DSH Desktop один раз, полностью закройте и повторите проверку."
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
				p.installed(title)
				continue
			}
			if _, exists := profile.Dependencies[id]; exists {
				p.add(title, "Уже добавлен в профиль. Проверьте включение в DSH Desktop.", nil)
				continue
			}
			if version := r.DSH[id]; version == "" {
				p.add(title, r.DSHManual[id]+" Проверьте совместимость в DSH Desktop · "+id, nil)
				continue
			}
			spec := id + "@" + r.DSH[id]
			p.add(title, "Закройте DSH Desktop · профиль desktop · "+spec, func() (string, error) {
				if _, err := t.run(dsh, "plugin", "--profile", "desktop", "add", spec); err != nil {
					if strings.Contains(err.Error(), "--accept-risk") || strings.Contains(err.Error(), "incompatible") {
						return "", fmt.Errorf("DSH отклонил несовместимый плагин %s. Проверьте версию в DSH Desktop", id)
					}
					return "", err
				}
				return "Добавлен в профиль desktop", nil
			})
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
