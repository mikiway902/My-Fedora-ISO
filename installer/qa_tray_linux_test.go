package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

// A private StatusNotifierWatcher accepts a real application's registration.
// The test never subscribes to the host desktop.
type qaTrayWatcher struct{ registered chan string }

func (w *qaTrayWatcher) RegisterStatusNotifierItem(id string) *dbus.Error {
	select {
	case w.registered <- id:
	default:
	}
	return nil
}

func TestArchTray(t *testing.T) {
	if os.Getenv("MY_FEDORA_QA_TRAY") != "localsend" {
		t.Skip("requires isolated Arch guest with LocalSend and Xvfb")
	}
	if os.Geteuid() == 0 || os.Getenv("HOME") != "/home/lab" || os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" || strings.TrimSpace(smallText("/sys/class/dmi/id/product_name")) != "My Fedora Arch QA" || smallText("/tmp/my-fedora-lab") != "disposable\n" {
		t.Fatal("requires private guest session")
	}
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	const name = "org.kde.StatusNotifierWatcher"
	const object = dbus.ObjectPath("/StatusNotifierWatcher")
	w := &qaTrayWatcher{registered: make(chan string, 1)}
	if err = bus.Export(w, object, name); err != nil {
		t.Fatal(err)
	}
	_, err = prop.Export(bus, object, prop.Map{name: {
		"IsStatusNotifierHostRegistered": {Value: true},
		"RegisteredStatusNotifierItems":  {Value: []string{}},
		"ProtocolVersion":                {Value: int32(0)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := bus.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(r, err)
	}
	h := host(command)
	copy := qaInstalled(t, h, "extra:localsend", 1)
	if copy.ID != "localsend-bin" || h.native != "pacman" || !copy.aur || activeProcesses(h).copyBusy(copy) {
		t.Fatal("requires inactive AUR package")
	}
	cmd := exec.Command("/usr/bin/localsend", "--hidden")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	select {
	case id := <-w.registered:
		t.Log("registered tray item", id)
	case <-time.After(22 * time.Second):
		t.Fatal("no tray item")
	}
	time.Sleep(2 * time.Second)
	if _, err := exec.Command("xdotool", "getdisplaygeometry").Output(); err != nil {
		t.Fatal(err)
	}
	if windows, err := exec.Command("xdotool", "search", "--onlyvisible", "--pid", strconv.Itoa(cmd.Process.Pid)).Output(); err == nil || len(windows) > 0 || exitCode(err) != 1 {
		t.Fatal("visible window", string(windows), err)
	}
	t.Log("no visible LocalSend window, process active")
	active := activeProcesses(h)
	item := component{Key: "aur:" + copy.ID, id: copy.ID, Title: copy.Title, manager: "aur", Current: copy.Version, Next: "qa", custom: func() error { t.Fatal("attempted update"); return nil }}
	if !active.copyBusy(copy) || !active.updating(item) {
		t.Fatal("tray process ignored")
	}
	d := &desktop{dir: t.TempDir()}
	s := session{desktop: d, run: h.run}
	r := updateReport{Items: []component{item}}
	s.applyUpdates(h, &r, map[string]component{item.Key: item}, false, nil)
	if len(r.Deferred) != 1 || len(d.waiting) != 1 || s.pendingUpdates(time.Now()) {
		t.Fatal(r, d.waiting)
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if activeProcesses(h).updating(item) {
		t.Fatal("process still reported")
	}
	t.Log("copy busy, update deferred while in tray, process gone after exit")
}
