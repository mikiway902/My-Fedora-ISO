package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Opt-in only. A real package-manager smoke test for a new, disposable,
// rootless Podman container. Never substitutes command output or performs
// workstation installation. The container has no desktop Polkit agent.
func TestContainerPackageLifecycle(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_CONTAINER") != "tree" || os.Geteuid() != 0 {
		t.Skip("requires disposable Podman")
	}
	if _, err := os.Stat("/run/.containerenv"); err != nil || smallText("/tmp/my-fedora-lab") != "disposable\n" {
		t.Fatal("not a prepared test container")
	}
	h := host(command)
	manager := h.nativeSource()
	if manager != "apt" && manager != "pacman" && manager != "zypper" && manager != "rpm" {
		t.Fatal("unsupported host", manager)
	}
	check := h.has
	h.has = func(name string) bool { return name == "pkexec" || check(name) }
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd == "/usr/bin/pkexec" {
			if len(args) < 2 || !slices.Contains([]string{"/usr/bin/dnf5", "/usr/bin/rpm", "/usr/bin/apt-get", "/usr/bin/dpkg", "/usr/bin/zypper", "/usr/bin/pacman"}, args[0]) || !strings.Contains(strings.Join(args, " "), "tree") {
				t.Fatal("unexpected transaction", args)
			}
			t.Log("transaction", args)
			return command(args[0], args[1:]...)
		}
		return command(cmd, args...)
	}
	get := func() (installedCopy, bool) {
		inv, err := h.checkedCopies()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range inv {
			if a.Key == "rpm:tree" {
				return a, true
			}
		}
		return installedCopy{}, false
	}
	if _, exists := get(); exists {
		t.Fatal("tree already installed")
	}
	prepare := func() *favoritePlan {
		p, e := h.plan(favoritesRequest{Selected: []string{"rpm:tree"}})
		if e != nil || len(p.Steps) != 1 {
			t.Fatal(p, e)
		}
		return p
	}
	p := prepare()
	t.Log("platform", manager, h.arch, "source", p.Steps[0].Detail)
	if p.Steps[0].execute == nil {
		t.Fatal(p.Steps[0].Detail)
	}
	if _, e := p.Steps[0].execute(); e != nil {
		t.Fatal(e)
	}
	a, ok := get()
	if !ok || a.Version == "" || prepare().Steps[0].State != "installed" {
		t.Fatal("install not confirmed", a)
	}
	t.Log("installed", a.Source, a.ID, a.Version)
	if _, e := command("tree", "--version"); e != nil {
		t.Fatal(e)
	}
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.managerUpdates(c, manager, map[string]bool{}); err != nil {
		t.Fatal("scan", err)
	}
	for _, op := range []string{"reinstall", "remove"} {
		plan, err := h.prepareCopy(copyRequest{Ref: a.Ref, Action: op})
		if err != nil {
			t.Fatal(op, err)
		}
		status, err := plan.execute()
		if err != nil {
			t.Fatal(op, err)
		}
		t.Log(op, status)
		a, ok = get()
		if ok != (op == "reinstall") {
			t.Fatal(op, a)
		}
	}
	if p = prepare(); p.Steps[0].State != "ready" {
		t.Fatal("not available again", p)
	}
}
func TestLiveReadOnly(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_READ") != "1" {
		t.Skip("read-only workstation QA")
	}
	h := host(command)
	r := h.hardware()
	if len(r.Devices) == 0 {
		t.Fatal("no hardware")
	}
	t.Log("secure boot", r.Secure)
	for _, d := range r.Devices {
		t.Log(d.Kind, d.Driver, d.Package, d.Version, d.State)
	}
	inv := h.installedApps()
	t.Log("installed", len(inv.Items), "errors", len(inv.Errors))
	for _, a := range inv.Items {
		if slices.Contains([]string{ruKey, "rpm:ascon-kompas-study-v25", "rpm:ascon-polynom-library-24.0", "local:mathcad15"}, a.Key) {
			t.Log("inventory", a.Key, a.Source, a.Version, a.Active)
		}
	}
	if len(inv.Errors) > 0 {
		t.Fatal(inv.Errors)
	}
	sel := favoritesRequest{Selected: []string{dshKey, ruKey, "gnome:quick-settings-audio-panel@rayzeq.github.io", "gnome:ResourceBuzzLite@hridoybuzz.dev"}, Manual: []string{"rpm:ascon-kompas-study-v25", "rpm:ascon-polynom-library-24.0", "local:mathcad15"}, Presets: map[string][]string{dshKey: {}}}
	if exe := filepath.Join("/opt/DeepSeek Harness/resources/runtime/cli/bin", "dsh"); h.has(exe) {
		r, err := readRecipes()
		if err != nil {
			t.Fatal(err)
		}
		for key := range r.DSH {
			sel.Presets[dshKey] = append(sel.Presets[dshKey], key)
		}
		for key := range r.DSHManual {
			sel.Presets[dshKey] = append(sel.Presets[dshKey], key)
		}
	}
	p, e := h.plan(sel)
	if e != nil {
		t.Fatal(e)
	}
	groups := map[string]int{}
	for _, s := range p.Steps {
		groups[s.State]++
	}
	t.Log("preview only", groups)
	updates, err := h.ruUpdate()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range updates {
		t.Log(u.Title, u.Current, u.Next, "auto", u.Auto)
	}
}

// The caller supplies an empty directory in a scratch lab. All downloads
// and generated state stay there. This test never installs on the host.
func TestBuildOfflineFixture(t *testing.T) {
	dir := os.Getenv("MY_FEDORA_QA_BUILD_SET")
	if dir == "" {
		t.Skip("requires a fresh directory and network access")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 || !filepath.IsAbs(dir) {
		t.Fatal("an absolute path to an empty staging directory is required")
	}
	h := host(command)
	h.home = dir
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	p, err := h.offlinePlan(c, "", []string{"rpm:tree", "rpm:jq", "extra:localsend"})
	if err != nil {
		t.Fatal(err)
	}
	status, err := p.execute()
	if err != nil {
		t.Fatal(err)
	}
	t.Log(status)
	sets, err := os.ReadDir(h.offlineRoot())
	if err != nil || len(sets) != 1 {
		t.Fatal(sets, err)
	}
	m, _, err := h.readSet(c, sets[0].Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range m.Files {
		t.Log(f.Name, f.Version, f.Arch, f.SHA256)
	}
}

// The fixture is copied into a new Fedora 45 container with no network.
// Only the Polkit prompt is replaced. DNF, RPM and the files are real.
func TestContainerOffline(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_CONTAINER") != "offline" || os.Geteuid() != 0 {
		t.Skip("requires disposable Podman")
	}
	if _, err := os.Stat("/run/.containerenv"); err != nil || smallText("/tmp/my-fedora-lab") != "disposable\n" ||
		!strings.Contains(smallText("/etc/os-release"), "\nID=fedora\n") {
		t.Fatal("not a prepared Fedora container")
	}
	h := host(command)
	if len(strings.Fields(smallText("/proc/net/route"))) > 11 {
		t.Fatal("requires no outbound routes")
	}
	h.fedora = true
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd == "/usr/bin/pkexec" {
			if len(args) < 3 || args[0] != "/usr/bin/dnf5" || !slices.Contains(args, "install") ||
				!(slices.Contains(args, "--repo=my-fedora-offline") || slices.Contains(args, "--disable-repo=*")) ||
				!slices.Contains(args, "--setopt=localpkg_gpgcheck=1") {
				t.Fatal("unexpected transaction", args)
			}
			t.Log("transaction", args)
			return command(args[0], args[1:]...)
		}
		return command(cmd, args...)
	}
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	sets, err := os.ReadDir(h.offlineRoot())
	if err != nil || len(sets) != 1 {
		t.Fatal(sets, err)
	}
	id := sets[0].Name()
	p, err := h.offlinePlan(c, id, nil)
	if err != nil || p.execute == nil || p.Token == "" {
		t.Fatal(p, err)
	}
	for _, step := range p.Steps {
		t.Log(step)
	}
	result, err := p.execute()
	if err != nil {
		t.Fatal(err)
	}
	t.Log(result)
	for _, name := range []string{"tree", "jq"} {
		version, err := command(name, "--version")
		if err != nil {
			t.Fatal(err)
		}
		t.Log(strings.Split(version, "\n")[0])
	}
	exe := filepath.Join(h.home, "Applications", "localsend.AppImage")
	if _, err := managedReceipt("extra:localsend", exe); err != nil {
		t.Fatal(err)
	}
	if path := launchPath(desktopCommand(smallText(filepath.Join(h.dataHome(), "applications", "my-fedora-localsend.desktop")))); path != exe {
		t.Fatal(path)
	}
	again, err := h.offlinePlan(c, id, nil)
	if err != nil || again.Token != "" || again.execute != nil {
		t.Fatal("duplicate install offered", again, err)
	}
	t.Log("duplicate install skipped")
}

// Additional real-world cases run only in fresh container filesystems.
// The switch test executes the exact preview generated by the application.
func qaLifecycleHost(t *testing.T, mode string) target {
	t.Helper()
	if os.Getenv("MY_FEDORA_QA_CONTAINER") != mode || os.Geteuid() != 0 {
		t.Skip("requires disposable Podman")
	}
	if _, e := os.Stat("/run/.containerenv"); e != nil || smallText("/tmp/my-fedora-lab") != "disposable\n" || os.Getenv("HOME") != "/root" {
		t.Fatal("requires prepared container")
	}
	h := host(command)
	check := h.has
	h.has = func(name string) bool { return name == "pkexec" || check(name) }
	if strings.Contains(smallText("/etc/os-release"), "\nID=fedora\n") && check("dnf5") {
		if _, e := os.Stat("/run/ostree-booted"); os.IsNotExist(e) {
			h.fedora = true
		}
	}
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd == "/usr/bin/pkexec" {
			if len(args) < 2 || !slices.Contains([]string{"/usr/bin/dnf5", "/usr/bin/rpm", "/usr/bin/dpkg", "/usr/bin/apt-get", "/usr/bin/pacman", "/usr/bin/zypper"}, args[0]) {
				t.Fatal("unexpected transaction", args)
			}
			allowed := false
			for _, token := range args[1:] {
				for _, n := range []string{"tree", "localsend", "keepassxc", "7zip", "rudesktop"} {
					if token == n || strings.HasPrefix(token, n+".") || strings.HasPrefix(token, n+"-") || strings.HasPrefix(token, n+"=") || filepath.Base(token) == n+".deb" {
						allowed = true
					}
				}
			}
			if !allowed {
				t.Fatal("unexpected package", args)
			}
			t.Log("transaction", args)
			return command(args[0], args[1:]...)
		}
		return command(cmd, args...)
	}
	return h
}
func qaInstalled(t *testing.T, h target, key string, want int) installedCopy {
	t.Helper()
	all, err := h.checkedCopies()
	if err != nil {
		t.Fatal(err)
	}
	var found []installedCopy
	for _, a := range all {
		if a.Key == key {
			found = append(found, a)
		}
	}
	if len(found) != want {
		t.Fatalf("expected %d copies of %s, got %+v", want, key, found)
	}
	if want == 0 {
		return installedCopy{}
	}
	t.Log("installed", found[0].Source, found[0].ID, found[0].Version, "active", found[0].Active)
	return found[0]
}
func qaApply(t *testing.T, h target, a installedCopy, op string) {
	t.Helper()
	p, err := h.prepareCopy(copyRequest{Ref: a.Ref, Action: op})
	if err != nil {
		t.Fatal(op, err)
	}
	if p.Token == "" || p.execute == nil {
		t.Fatal("no preview")
	}
	result, err := p.execute()
	if err != nil {
		t.Fatal(op, err)
	}
	t.Log(op, result)
}
func TestContainerUpgrade(t *testing.T) {
	h := qaLifecycleHost(t, "upgrade")
	key := "rpm:tree"
	if h.fedora {
		key = "rpm:7zip"
	}
	a := qaInstalled(t, h, key, 1)
	qaApply(t, h, a, "update")
	b := qaInstalled(t, h, key, 1)
	if b.Version == "" || b.Version == a.Version {
		t.Fatal("version unchanged")
	}
	qaApply(t, h, b, "remove")
	qaInstalled(t, h, key, 0)
}
func TestContainerDEB(t *testing.T) {
	h := qaLifecycleHost(t, "upgrade")
	if h.native != "apt" {
		t.Skip("APT test")
	}
	const key = "extra:localsend"
	qaInstalled(t, h, key, 0)
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	qaDirectUpgrade(t, h, c, "deb")
	a := qaInstalled(t, h, key, 1)
	if os.Getenv("MY_FEDORA_QA_EXPECT_APT_CONFLICT") == "1" {
		return
	}
	if !directVersionMatches("deb", a.Version, c.Pins[key][h.arch]["deb"].Version) {
		t.Fatal(a.Version)
	}
	qaApply(t, h, a, "remove")
	qaInstalled(t, h, key, 0)
}
func TestContainerSwitch(t *testing.T) {
	h := qaLifecycleHost(t, "switch")
	if !h.fedora {
		t.Fatal("requires Fedora")
	}
	const key = "extra:keepassxc"
	a := qaInstalled(t, h, key, 1)
	if a.Source != "RPM" {
		t.Fatal(a)
	}
	qaApply(t, h, a, "switch-appimage")
	b := qaInstalled(t, h, key, 1)
	if !b.managed || b.Source != "AppImage" || !executable(b.Path) {
		t.Fatal(b)
	}
	qaApply(t, h, b, "switch-rpm")
	c := qaInstalled(t, h, key, 1)
	if c.Source != "RPM" || c.ID != a.ID || executable(b.Path) {
		t.Fatal(c)
	}
	if _, err := os.Lstat(filepath.Join(h.dataHome(), "applications", "my-fedora-keepassxc.desktop")); !os.IsNotExist(err) {
		t.Fatal("launcher left behind")
	}
	qaApply(t, h, c, "remove")
	qaInstalled(t, h, key, 0)
}

// Run twice in a disposable, offline Silverblue VM, on different boots.
// A dedicated guest name, OS marker, unprivileged user and fixture are
// required together. No write operation on a system package is allowed.
func TestAtomicVM(t *testing.T) {
	phase := os.Getenv("MY_FEDORA_QA_ATOMIC")
	if phase == "" {
		t.Skip("requires isolated Silverblue guest")
	}
	if (phase != "first" && phase != "reboot") || os.Geteuid() == 0 ||
		strings.TrimSpace(smallText("/sys/class/dmi/id/product_name")) != "MyFedoraQALab" ||
		!strings.Contains(smallText("/etc/os-release"), "VARIANT_ID=silverblue") {
		t.Fatal("requires the isolated Silverblue VM")
	}
	if _, err := os.Stat("/run/ostree-booted"); err != nil {
		t.Fatal(err)
	}
	h := host(func(cmd string, args ...string) (string, error) {
		switch cmd {
		case "rpm":
			if len(args) == 0 || args[0] != "-qa" {
				t.Fatal(cmd, args)
			}
		case "flatpak":
			if len(args) == 0 || args[0] != "list" {
				t.Fatal(cmd, args)
			}
		default:
			t.Fatal("unexpected package operation", cmd, args)
		}
		return command(cmd, args...)
	})
	if h.nativeSource() != "" || h.fedora || !h.has("flatpak") || !slices.Equal(h.order(), []string{"flatpak", "appimage"}) {
		t.Fatal("unsafe sources", h.nativeSource(), h.order())
	}
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	const key = "extra:localsend"
	t.Log(phase, "available", h.choices(c.Apps[key], sourcePrefs{}, key))
	if choices := h.choices(c.Apps[key], sourcePrefs{}, key); !slices.Equal(choices, []string{"flatpak", "appimage"}) {
		t.Fatal(choices)
	}
	if _, e := h.offlinePlan(c, "", []string{"rpm:tree"}); e == nil {
		t.Fatal("system RPM offered")
	}
	const id = "20270101-070000-10301030"
	path := filepath.Join(h.offlineRoot(), id)
	check := filepath.Join(h.home, ".boot-check")
	fingerprint := bootFingerprint()
	if fingerprint == "" {
		t.Fatal("missing boot fingerprint")
	}
	exe, err := installPath()
	if err != nil {
		t.Fatal(err)
	}
	d := desktop{prefs: preferences{Hours: 12}, source: filepath.Join(h.home, "my-fedora"), dir: filepath.Join(h.home, ".config/my-fedora"), exe: exe}
	if phase == "first" {
		if _, e := os.Lstat(check); !os.IsNotExist(e) {
			t.Fatal("first boot already run")
		}
		if err = d.install(); err != nil {
			t.Fatal(err)
		}
		m, err := h.inspectSet(path, c, []string{key})
		if err != nil {
			t.Fatal(err)
		}
		if err = writeJSON(filepath.Join(path, "manifest.json"), m); err != nil {
			t.Fatal(err)
		}
		p, err := h.offlinePlan(c, id, nil)
		if err != nil || p.execute == nil {
			t.Fatal(p, err)
		}
		res, err := p.execute()
		if err != nil {
			t.Fatal(err)
		}
		t.Log(res)
		if err = os.WriteFile(check, []byte(fingerprint), 0600); err != nil {
			t.Fatal(err)
		}
	} else if before := smallText(check); before == "" || before == fingerprint {
		t.Fatal("missing reboot")
	}
	d.inspect()
	if !d.installed || !d.current {
		t.Fatal("installed executable changed")
	}
	version, err := command(exe, "--version")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("user installation", strings.TrimSpace(version))
	p, err := h.offlinePlan(c, id, nil)
	if err != nil || p.execute != nil || p.Token != "" {
		t.Fatal("duplicate install offered", p, err)
	}
	a := qaInstalled(t, h, key, 1)
	if !a.Active || !a.managed || a.Source != "AppImage" || slices.Contains(a.Actions, "switch-rpm") {
		t.Fatal(a)
	}
	t.Log("verified source, executable, user launcher, no system package changes")
}

// Reference versions published by LocalSend, used by opt-in container tests.
// Never add a superseded release to the user's install catalog.
func qaDirectUpgrade(t *testing.T, h target, c sourceCatalog, src string) {
	t.Helper()
	const key = "extra:localsend"
	pins := map[string]string{
		"deb":      "dae68192ad43a59a68df06454eb5fa4e9a9f86a343fe430165efd8b18863d0f4",
		"appimage": "c873bd1480f9756e117ccca668a698bed9e506447884059a7d37d5d64fb65fe2",
	}
	if h.arch != "amd64" || pins[src] == "" {
		t.Fatal("requires x86-64")
	}
	prev, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	ending := map[string]string{"appimage": "AppImage", "deb": "deb"}[src]
	prev.Pins[key][h.arch][src] = artifact{
		URL:     "https://github.com/localsend/localsend/releases/download/v1.18.0/LocalSend-1.18.0-linux-x86-64." + ending,
		Version: "1.18.0", SHA256: pins[src],
	}
	if _, err = h.installSource(prev, key, src); err != nil {
		t.Fatal(err)
	}
	a := qaInstalled(t, h, key, 1)
	if !strings.HasPrefix(a.Version, "1.18.0") {
		t.Fatal(a.Version)
	}
	options, err := h.directUpdates(c, map[string]bool{})
	if err != nil || len(options) != 1 || options[0].Current != "1.18.0" || options[0].Next != c.Pins[key][h.arch][src].Version {
		t.Fatal("unexpected updates", options, err)
	}
	err = options[0].custom()
	if src == "deb" && os.Getenv("MY_FEDORA_QA_EXPECT_APT_CONFLICT") == "1" {
		if !errors.Is(err, errDebConflict) || !strings.Contains(err.Error(), "libappindicator3-1") {
			t.Fatal("expected blocked library removal", err)
		}
		if b := qaInstalled(t, h, key, 1); a.Version != b.Version {
			t.Fatal("blocked transaction changed version")
		}
		t.Log("verified conflict blocked before Polkit", err)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Log("verified upgrade", src, options[0].Current, "->", options[0].Next)
}
func TestContainerAppImageRollback(t *testing.T) {
	h := qaLifecycleHost(t, "rollback")
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	const key = "extra:localsend"
	qaInstalled(t, h, key, 0)
	qaDirectUpgrade(t, h, c, "appimage")
	a := qaInstalled(t, h, key, 1)
	if a.Rollback != "1.18.0" || a.Version != c.Pins[key][h.arch]["appimage"].Version {
		t.Fatal(a)
	}
	qaApply(t, h, a, "reinstall")
	a = qaInstalled(t, h, key, 1)
	if a.Rollback != "1.18.0" {
		t.Fatal("lost rollback on reinstall")
	}
	qaApply(t, h, a, "rollback")
	b := qaInstalled(t, h, key, 1)
	if b.Version != "1.18.0" || b.build != "c873bd1480f9756e117ccca668a698bed9e506447884059a7d37d5d64fb65fe2" || !b.Active {
		t.Fatal(b)
	}
	qaApply(t, h, b, "remove")
	qaInstalled(t, h, key, 0)
	for _, path := range []string{b.Path, previousDir(b.Path, b.Key), b.Launcher} {
		if path != "" {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("unexpected file left after removal", path, err)
			}
		}
	}
	t.Log("AppImage, fallback and owned launcher removed")
}

// Both paths use the real xterm and yay in an isolated Arch system.
// All terminal interaction belongs to the external test harness.
func TestContainerAUR(t *testing.T) {
	mode := os.Getenv("MY_FEDORA_QA_AUR")
	if (mode != "test" && mode != "confirm") || os.Geteuid() == 0 {
		t.Skip("requires a disposable Arch environment with Xvfb")
	}
	_, containerErr := os.Stat("/run/.containerenv")
	guest := strings.TrimSpace(smallText("/sys/class/dmi/id/product_name")) == "My Fedora Arch QA"
	if os.Getenv("HOME") != "/home/lab" || (containerErr != nil && !guest) {
		t.Fatal("requires a prepared test container or VM")
	}
	h := host(command)
	cmd, terminal := h.aurTools()
	if h.native != "pacman" || cmd != "yay" || terminal != "xterm" {
		t.Fatal(cmd, terminal)
	}
	c, err := sourcesFor(h)
	if err != nil {
		t.Fatal(err)
	}
	const key = "extra:localsend"
	r := newResolver(h, c, sourcePrefs{}, nil)
	if ok, err := r.probe(key, "aur", "localsend-bin"); err != nil || !ok {
		t.Fatal("probe", err)
	}
	t.Log("verified AUR ID", c.Apps[key]["aur"])
	qaInstalled(t, h, key, 0)
	if mode == "confirm" {
		if !guest || smallText("/tmp/my-fedora-lab") != "disposable\n" {
			t.Fatal("confirmation requires a disposable Arch image")
		}
		status, e := h.installSource(c, key, "aur")
		if e != nil {
			t.Fatal(e)
		}
		copy := qaInstalled(t, h, key, 1)
		if copy.ID != "localsend-bin" || copy.Version == "" || !strings.Contains(status, copy.Version) {
			t.Fatal("package or version mismatch", copy, status)
		}
		again, e := h.installSource(c, key, "aur")
		if e != nil || !strings.HasPrefix(again, "Уже установлено") {
			t.Fatal("repeat should not start a build", again, e)
		}
		t.Log(status, "duplicate skipped")
		return
	}
	_, err = h.installSource(c, key, "aur")
	if err == nil {
		t.Fatal("reported success after cancellation")
	}
	t.Log("terminal interrupted", err)
	qaInstalled(t, h, key, 0)
}

// Inspect the package headers and a transaction from the vendor's older
// metadata. No binaries, service units or scriptlets from the vendor run.
func TestContainerRuPreview(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_CONTAINER") != "ru-preview" {
		t.Skip("requires vendor fixtures in disposable Podman")
	}
	if _, err := os.Stat("/run/.containerenv"); err != nil || smallText("/tmp/my-fedora-lab") != "disposable\n" {
		t.Fatal("not a prepared test container")
	}
	h := host(command)
	has := h.has
	h.has = func(name string) bool { return name == "pkexec" || has(name) }
	src, a := h.ruPackage()
	if src == "" {
		t.Fatal("no compatible download")
	}
	path := filepath.Join("/qa", filepath.Base(a.URL))
	old := strings.Replace(path, a.Version, "3.1.280", 1)
	if hash, err := fileDigest(path); err != nil || hash != a.SHA256 {
		t.Fatal("unexpected hash", err)
	}
	for name, version := range map[string]string{old: "3.1.280", path: a.Version} {
		if err := h.validatePackage(name, src, "rudesktop", version); err != nil {
			t.Fatal(name, err)
		}
		t.Log(filepath.Base(name), "verified", version)
	}
	rows, err := h.ruUpdate()
	if err != nil || len(rows) != 1 || rows[0].Current != "3.1.280" || rows[0].Next != a.Version || rows[0].Auto {
		t.Fatal("preview", rows, err)
	}
	t.Log("manual update", rows[0].Current, "→", rows[0].Next)
	if src == "ghdeb" {
		if err := debPreflight(h.run, path); err != nil {
			t.Fatal(err)
		}
		t.Log("DEB simulation without dependent removals")
	}
}

// The container can read the PCI driver's name in sysfs. It gets neither
// writable host mounts nor a physical device. Only its RPM database changes.
func TestContainerFirmware(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_CONTAINER") != "firmware" || os.Geteuid() != 0 {
		t.Skip("requires disposable Fedora 45")
	}
	if _, err := os.Stat("/run/.containerenv"); err != nil || smallText("/tmp/my-fedora-lab") != "disposable\n" || !strings.Contains(smallText("/etc/os-release"), "ID=fedora\n") {
		t.Fatal("not a prepared Fedora container")
	}
	h := host(command)
	check := h.has
	h.has = func(name string) bool { return name == "pkexec" || check(name) }
	h.fedora = h.has("dnf5")
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd == "/usr/bin/pkexec" {
			if len(args) != 6 || !slices.Equal(args[:5], []string{"/usr/bin/dnf5", "-y", "--repo=fedora,updates", "--setopt=*.gpgcheck=1", "install"}) || !strings.HasPrefix(args[5], "mt7xxx-firmware-") || !strings.HasSuffix(args[5], ".noarch") {
				t.Fatal("unexpected package", args)
			}
			t.Log("transaction in container", args)
			return command(args[0], args[1:]...)
		}
		return command(cmd, args...)
	}
	const pkg = "mt7xxx-firmware"
	var dev device
	for _, a := range h.hardware().Devices {
		if a.Offer && a.Package == pkg {
			dev = a
			break
		}
	}
	if dev.Driver == "" {
		t.Skip("no supported MediaTek PCI device visible")
	}
	d := desktop{dir: t.TempDir()}
	plan, err := h.driverPlan(&d, dev.Name, pkg)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("detected", dev.Driver, plan.Steps[2])
	if _, err = plan.execute(); err != nil {
		t.Fatal(err)
	}
	var checks []driverCheck
	if err = readJSON(d.driverPath(), &checks); err != nil || len(checks) != 1 || checks[0].Package != pkg || checks[0].Version == "" || checks[0].Boot == "" {
		t.Fatal("missing verification marker", err)
	}
	record := checks[0]
	report := h.hardware()
	report.confirm(record)
	t.Log("installed", record.Package, record.Version, report.Notes[len(report.Notes)-1])
	if !slices.ContainsFunc(report.Devices, func(a device) bool { return a.Package == pkg && a.Version == record.Version && !a.Offer }) {
		t.Fatal("installation not visible")
	}
	if _, err = plan.execute(); err == nil {
		t.Fatal("stale offer accepted")
	}
}

// Disposable DSH profile initialized from the CLI template. The test image
// contains only the CLI runtime and has no access to the user's real profile.
func TestContainerDSH(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_CONTAINER") != "dsh" {
		t.Skip("requires isolated DSH CLI")
	}
	if _, err := os.Stat("/run/.containerenv"); err != nil || smallText("/tmp/my-fedora-lab") != "disposable\n" || os.Getenv("DSH_HOME") != "/home/lab/.dsh" || os.Geteuid() == 0 {
		t.Fatal("not an unprivileged test profile")
	}
	h := host(command)
	_, version, err := h.dshCLI()
	if err != nil || version != dshTested {
		t.Fatal(version, err)
	}
	r, err := readRecipes()
	if err != nil {
		t.Fatal(err)
	}
	before, err := h.readDSH()
	if err != nil || len(before.Dependencies) > 0 || before.DSH.Profile.Bundles == nil {
		t.Fatal("expected empty profile", err)
	}
	var ids []string
	for id := range r.DSH {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	t.Log("DSH CLI", version, "pins", len(ids), "manual", len(r.DSHManual))
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			p := favoritePlan{}
			h.plugins(&p, r, dshKey, []string{id}, "DSH", map[string]string{id: id})
			if len(p.Steps) != 1 || p.Steps[0].execute == nil {
				t.Fatal(p.Steps)
			}
			if _, err := p.Steps[0].execute(); err != nil {
				t.Fatal(err)
			}
			h.plugins(&p, r, dshKey, []string{id}, "DSH", map[string]string{id: id})
			if p.Steps[1].State != "installed" {
				t.Fatal(p.Steps[1].Detail)
			}
			t.Log("confirmed", id, r.DSH[id])
		})
	}
	after, err := h.auditDSH(version)
	if err != nil {
		t.Fatal(err)
	}
	if err = sameDSHState(before, after); err != nil {
		t.Fatal(err)
	}
	t.Log("dependencies", len(after.Dependencies), "enabled bundles", len(after.DSH.Profile.Bundles))
}

// The extension is never enabled. Both its files and a real GSettings
// keyfile live in the test directory. No user's GNOME session is contacted.
func TestGNOMEExtensionCycle(t *testing.T) {
	major := os.Getenv("MY_FEDORA_QA_GNOME")
	if major != "50" && major != "51" {
		t.Skip("requires isolated GNOME CLI and access to extensions.gnome.org")
	}
	tmp := t.TempDir()
	for k, v := range map[string]string{
		"HOME": tmp, "XDG_DATA_HOME": filepath.Join(tmp, "data"), "XDG_CONFIG_HOME": filepath.Join(tmp, "config"),
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"), "XDG_CURRENT_DESKTOP": "GNOME", "GSETTINGS_BACKEND": "keyfile",
	} {
		t.Setenv(k, v)
	}
	h := host(command)
	if version, err := h.shellVersion(); err != nil || version != major {
		t.Fatal(version, major, err)
	}
	const audio = "quick-settings-audio-panel@rayzeq.github.io"
	const buzz = "ResourceBuzzLite@hridoybuzz.dev"
	accepted, blocked, schema, key := audio, buzz, "org.gnome.shell.extensions.quick-settings-audio-panel", "always-show-input-volume-slider"
	if major == "50" {
		accepted, blocked, schema, key = buzz, audio, "org.gnome.shell.extensions.resourcebuzz-lite", "decimalsstatus"
	}
	plan := func(id string) favoriteStep {
		var p favoritePlan
		h.planExtension(&p, id, id)
		if len(p.Steps) != 1 {
			t.Fatal("missing step")
		}
		return p.Steps[0]
	}
	if step := plan(blocked); step.execute != nil || !strings.Contains(step.Detail, "Нет проверенной версии") {
		t.Fatal(step)
	}
	t.Log("GNOME", major, "blocked", blocked)
	dir := filepath.Join(h.dataHome(), "gnome-shell/extensions", accepted)
	install := func() {
		step := plan(accepted)
		if step.execute == nil {
			t.Fatal(step.Detail)
		}
		if _, err := step.execute(); err != nil {
			t.Fatal(err)
		}
		if again := plan(accepted); again.State != "installed" || again.execute != nil {
			t.Fatal(again)
		}
		t.Log(accepted, "installed and verified", extensionPins[accepted].Version)
	}
	install()
	setting := func(op string, value ...string) string {
		args := []string{"--schemadir", filepath.Join(dir, "schemas"), op, schema, key}
		out, err := command("gsettings", append(args, value...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	want := "true"
	if setting("get") == "true" {
		want = "false"
	}
	setting("set", want)
	if setting("get") != want {
		t.Fatal("setting not persisted")
	}
	if err := os.Rename(dir, filepath.Join(tmp, "first-install")); err != nil {
		t.Fatal(err)
	}
	install()
	if setting("get") != want {
		t.Fatal("preference lost")
	}
	t.Log("GSettings value survived reinstallation", key, want)
}
