package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (t target) releaseItem(cache releaseCache, c sourceCatalog, key, src, scope, installed string, opt choice, old receipt) (component, error) {
	a, err := cache.latest(key, t.arch, src)
	if err != nil {
		return component{}, err
	}
	if a.Version == "" {
		return component{}, fmt.Errorf("нет проверенной сборки для %s", t.arch)
	}
	if _, ok := releaseNumber(installed); !ok {
		return component{}, fmt.Errorf("не распознана версия %s", installed)
	}
	// Do not move an installed stable build onto a release candidate.
	if key == dshKey && strings.Contains(a.Version, "-rc.") && !strings.Contains(installed, "-rc.") {
		return component{}, nil
	}
	if !newerRelease(a.Version, installed) {
		return component{}, nil
	}
	name := sourceNames[src] + " · " + releaseRepos[key]
	if key == dshKey {
		name += " · сборка сообщества без подписи"
	}
	if src == "canary" {
		if scope == "--system" {
			name += " · система"
		} else {
			name += " · пользователь"
		}
	}
	id := c.Apps[key][src]
	auto := (src == "appimage" || src == "canary" && scope == "--user") && opt.VendorAuto
	item := component{Key: "release:" + src + ":" + scope + ":" + id + ":" + a.SHA256, Title: c.Titles[key], Source: name, Current: installed, Next: a.Version, manager: "direct", id: id, Auto: auto}
	item.custom = func() error {
		switch src {
		case "appimage":
			path := filepath.Join(t.home, "Applications", id+".AppImage")
			hash, err := fileDigest(path)
			if err != nil || hash != old.SHA256 {
				return fmt.Errorf("файл вручную изменён, обновление пропущено")
			}
			c.remember(key, t.arch, src, a)
			if _, err := directInstall(t, c, key, src, true); err != nil {
				return err
			}
			return saveReceipt(key, src, "present", a)
		case "canary":
			now, err := t.compassVersion(scope)
			if err != nil {
				return err
			}
			if now != installed {
				return fmt.Errorf("изменилась версия Compass, повторите проверку")
			}
		default:
			now, err := t.releaseInstalled(src, id)
			if err != nil {
				return err
			}
			if now != installed {
				return fmt.Errorf("установленная версия изменилась, повторите проверку")
			}
		}
		_, err := t.installRelease(key, src, scope, a, true)
		return err
	}
	return item, nil
}

func (t target) scanReleases(c sourceCatalog, pref sourcePrefs, add func(string, []component, error)) {
	if t.platform != "linux" || !filepath.IsAbs(t.home) || t.arch == "" {
		return
	}
	cache := releaseCache{}
	report := func(key, src, scope, version string, old receipt) {
		item, err := t.releaseItem(cache, c, key, src, scope, version, pref.Apps[key], old)
		var items []component
		if item.Key != "" {
			items = append(items, item)
		}
		add(c.Titles[key]+" · "+sourceNames[src], items, err)
	}
	var records map[string]receipt
	if err := readJSON(receiptPath(), &records); err != nil {
		records = nil
	}
	for _, key := range []string{dshKey, piKey} {
		rec := records[key]
		if rec.Source != "appimage" {
			continue
		}
		path := filepath.Join(t.home, "Applications", c.Apps[key]["appimage"]+".AppImage")
		hash, err := fileDigest(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || hash != rec.SHA256 {
			add(c.Titles[key], nil, fmt.Errorf("AppImage изменён, автоматическая замена отключена"))
			continue
		}
		report(key, "appimage", "--user", rec.Version, rec)
	}
	if t.fedora || t.native == "apt" {
		src, manager := "ghrpm", "rpm"
		if t.native == "apt" {
			src, manager = "ghdeb", "apt"
		}
		versions, err := t.inventory(manager, c)
		if err != nil {
			add(sourceNames[src], nil, err)
		} else {
			for _, key := range []string{dshKey, piKey, happKey} {
				id := c.Apps[key][src]
				v := versions[id]
				if v == "" || id == "" {
					continue
				}
				if key == happKey {
					var paths string
					if src == "ghrpm" {
						paths, err = t.run("rpm", "-ql", id)
					} else {
						paths, err = t.run("dpkg-query", "-L", id)
					}
					if err != nil || !strings.Contains("\n"+paths+"\n", "\n/opt/happ/bin/Happ\n") {
						add(c.Titles[key], nil, fmt.Errorf("не удалось подтвердить пакет Happ"))
						continue
					}
				}
				if src == "ghrpm" && key != happKey {
					origin, err := t.run("rpm", "-q", "--qf", "%{URL}", id)
					if err != nil || strings.TrimSuffix(strings.TrimSpace(origin), "/") != "https://github.com/"+releaseRepos[key] {
						add(c.Titles[key], nil, fmt.Errorf("установленный RPM из другого источника, замена пропущена"))
						continue
					}
				}
				report(key, src, "--system", normalizedVersion(v), receipt{})
			}
		}
	}
	if t.arch != "amd64" {
		return
	}
	if t.has("flatpak") {
		for _, scope := range []string{"--user", "--system"} {
			version, err := t.compassVersion(scope)
			if err != nil {
				add("Compass Canary", nil, err)
				continue
			}
			if version != "" {
				report(compassKey, "canary", scope, version, receipt{})
			}
		}
	}
	if t.discordLocal() {
		item, err := t.discordUpdate(pref.Apps[discordKey])
		var list []component
		if item.Key != "" {
			list = append(list, item)
		}
		add("Discord Stable", list, err)
	}
}
func (t target) discordUpdate(opt choice) (component, error) {
	current, err := t.discordVersion()
	if err != nil {
		return component{}, err
	}
	latest, err := latestDiscord()
	if err != nil {
		return component{}, err
	}
	if current != "" && !newerRelease(latest, current) {
		return component{}, nil
	}
	return component{Key: "discord:stable", Title: "Discord", Source: "Discord Stable · пользователь · закройте Discord перед обновлением", Current: current, Next: latest, Auto: opt.VendorAuto, manager: "direct", id: "discord", custom: func() error {
		now, err := t.discordVersion()
		if err != nil {
			return err
		}
		if now != current {
			return fmt.Errorf("Discord уже изменился, проверьте снова")
		}
		_, err = t.installDiscord(true, latest)
		return err
	}}, nil
}
