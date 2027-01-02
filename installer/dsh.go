package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"
)

const dshTested = "0.3.0-rc.3"

type dshProfile struct {
	Dependencies map[string]string
	DSH          struct{ Profile struct{ Bundles []string } }
}

func (t target) readDSH() (dshProfile, error) {
	var p dshProfile
	raw, err := t.profileFor(dshKey, "").read()
	if err != nil {
		return p, err
	}
	if raw != nil && (json.Unmarshal(raw, &p) != nil || p.DSH.Profile.Bundles == nil) {
		return p, fmt.Errorf("не удалось прочитать профиль DSH Desktop")
	}
	return p, nil
}
func (t target) dshCLI() (string, string, error) {
	exe := "/opt/DeepSeek Harness/resources/runtime/cli/bin/dsh"
	if t.platform != "linux" || !t.has(exe) {
		exe = "dsh"
	}
	if t.has(exe) {
		out, err := t.run(exe, "--version")
		v := strings.TrimPrefix(strings.TrimSpace(out), "v")
		if err == nil && versionPattern.MatchString(v) && !canaryPattern.MatchString(v) {
			return exe, v, nil
		}
	}
	return "", "", fmt.Errorf("не удалось подтвердить версию DSH CLI")
}

type dshManifest struct {
	Name, Version    string
	Engines          map[string]string
	DSH              struct{ Engines map[string]string }
	PeerDependencies map[string]string
}

func (m dshManifest) accepts(id, pin, version string) error {
	v, err := semver.StrictNewVersion(version)
	// The catalog/profile ID is a pnpm alias for this one tagged GitHub
	// distribution. Keep the alias for older profiles, validate its real name.
	expected := id
	if id == "dsh-qwen38-local-qol" && pin == "github:Yunado/dsh-qwen-local-qol#v0.4.5" && m.Version == "0.4.5" {
		expected = "dsh-local-qol"
	}
	if err != nil || m.Name != expected || m.Version == "" {
		return fmt.Errorf("не подтверждены метаданные %s для DSH %s", id, version)
	}
	ranges := []string{m.Engines["dsh"], m.DSH.Engines["dsh"], m.PeerDependencies["@deepseek-ai/dsh"]}
	for pkg, rule := range m.PeerDependencies {
		if strings.HasPrefix(pkg, "@deepseek-ai/dsh-") && rule != "*" {
			ranges = append(ranges, rule)
		}
	}
	checked := false
	for _, rule := range ranges {
		if rule == "" || rule == "*" {
			continue
		}
		c, e := semver.NewConstraint(rule)
		if e != nil || !c.Check(v) {
			return fmt.Errorf("%s %s · не подтверждена совместимость с DSH %s (%s)", id, m.Version, version, rule)
		}
		checked = true
	}
	if !checked && !(pin != "" && version == dshTested && m.Version == dshVersion(pin)) {
		return fmt.Errorf("%s %s · нет проверенного диапазона DSH %s", id, m.Version, version)
	}
	return nil
}
func dshVersion(pin string) string {
	if _, v, ok := strings.Cut(pin, "#v"); ok {
		return v
	}
	return pin
}
func (t target) checkDSHPlugin(id, version, pin string, exact bool) error {
	// All callers obtain IDs from the embedded catalog, never from a path in a profile.
	path := filepath.Join(filepath.Dir(t.profileFor(dshKey, "").path), "node_modules", id, "package.json")
	var m dshManifest
	if json.Unmarshal([]byte(smallText(path)), &m) != nil || exact && m.Version != dshVersion(pin) {
		return fmt.Errorf("версия плагина %s не подтверждена", id)
	}
	return m.accepts(id, pin, version)
}
func sameDSHState(before, after dshProfile) error {
	for id, spec := range before.Dependencies {
		if after.Dependencies[id] != spec || slices.Contains(before.DSH.Profile.Bundles, id) != slices.Contains(after.DSH.Profile.Bundles, id) {
			return fmt.Errorf("изменилось состояние прежнего плагина %s. Проверьте профиль DSH Desktop и снимок настроек", id)
		}
	}
	for _, id := range before.DSH.Profile.Bundles {
		if !slices.Contains(after.DSH.Profile.Bundles, id) {
			return fmt.Errorf("в профиле больше нет %s", id)
		}
	}
	return nil
}
func (t target) addDSH(id, pin, version string) (string, error) {
	exe, live, err := t.dshCLI()
	if err != nil || live != version || version != dshTested {
		return "", fmt.Errorf("версия DSH изменилась, повторите проверку")
	}
	before, err := t.readDSH()
	if err != nil || before.DSH.Profile.Bundles == nil || before.Dependencies[id] != "" || slices.Contains(before.DSH.Profile.Bundles, id) {
		return "", fmt.Errorf("профиль DSH изменился, повторите проверку")
	}
	if activeProcesses(t).busy("deepseek-harness", "") {
		return "", errAppRunning
	}
	profile := t.profileFor(dshKey, "")
	state, _, err := profile.capture()
	if err != nil {
		return "", err
	}
	if _, err = saveSnapshot(profile.profile, state); err != nil {
		return "", err
	}
	if _, err = t.run(exe, "plugin", "--profile", "desktop", "add", id+"@"+pin); err != nil {
		if strings.Contains(err.Error(), "--accept-risk") || strings.Contains(err.Error(), "incompatible") {
			return "", fmt.Errorf("DSH отклонил несовместимый плагин %s", id)
		}
		return "", err
	}
	_, now, err := t.dshCLI()
	if err != nil || now != version {
		return "", fmt.Errorf("после установки изменилась версия DSH")
	}
	after, err := t.readDSH()
	if err != nil {
		return "", err
	}
	if err = sameDSHState(before, after); err != nil {
		return "", err
	}
	if after.Dependencies[id] == "" || !slices.Contains(after.DSH.Profile.Bundles, id) {
		return "", fmt.Errorf("DSH не подтвердил добавление %s в профиль desktop. Проверьте плагины в DSH", id)
	}
	if err = t.checkDSHPlugin(id, now, pin, true); err != nil {
		return "", err
	}
	return "Проверено в профиле desktop · DSH " + now, nil
}
func (t target) auditDSH(version string) (dshProfile, error) {
	p, err := t.readDSH()
	if err != nil || p.DSH.Profile.Bundles == nil {
		return p, err
	}
	r, err := readRecipes()
	if err != nil {
		return p, err
	}
	var problems []string
	for _, id := range p.DSH.Profile.Bundles {
		if r.DSH[id] == "" && r.DSHManual[id] == "" {
			continue
		}
		if err := t.checkDSHPlugin(id, version, r.DSH[id], false); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) > 0 {
		return p, fmt.Errorf("проверьте активные плагины в DSH Desktop · %s", strings.Join(problems, " · "))
	}
	return p, nil
}
func (t target) guardDSH(version string, install action) (string, error) {
	before, err := t.auditDSH(version)
	if err != nil {
		return "", err
	}
	result, err := install()
	if err != nil {
		return "", err
	}
	after, err := t.auditDSH(version)
	if err == nil {
		err = sameDSHState(before, after)
	}
	if err != nil {
		return "", fmt.Errorf("DSH обновлён, проверьте плагины · %w", err)
	}
	return result, nil
}
