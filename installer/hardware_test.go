package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHardwareClassification(t *testing.T) {
	dir := t.TempDir()
	if sysDevice(dir, "A", "B").State == sysDevice(filepath.Join(dir, "missing"), "A", "B").State {
		t.Fatal("missing driver and missing information must differ")
	}
	if err := os.Symlink("/sys/bus/pci/drivers/amdgpu", filepath.Join(dir, "driver")); err != nil {
		t.Skip(err)
	}
	d := sysDevice(dir, "Видеокарта", "AMD")
	if d.Driver != "amdgpu" || d.Package != "amd-gpu-firmware" {
		t.Fatal(d)
	}
	for _, test := range []struct {
		fedora   bool
		packages map[string]string
		offer    bool
		msg      string
	}{{true, nil, false, "Не удалось"}, {false, map[string]string{}, false, "недоступен"}, {true, map[string]string{}, true, "отсутствует"}, {true, map[string]string{d.Package: "123"}, false, "установлен"}} {
		r := hardwareReport{Devices: []device{d, {Driver: "unknown", Package: d.Package}}}
		r.classify(test.fedora, test.packages)
		if r.Devices[0].Offer != test.offer || !strings.Contains(r.Devices[0].State, test.msg) || r.Devices[1].Offer {
			t.Fatalf("%+v", r.Devices)
		}
	}
	if secureState("SecureBoot enabled\n") != "Включён" || secureState("SecureBoot disabled") != "Выключен" || secureState("EFI variables are not supported") != "Нет данных" {
		t.Fatal("secure boot")
	}
	if pciNames("0000:03:00.0 VGA controller [0300]: Example Device [abcd:1234]")["0000:03:00.0"] != "Example Device [abcd:1234]" {
		t.Fatal("PCI")
	}
}
func TestHardwareDriverCandidate(t *testing.T) {
	h := inventoryHome(t)
	h.has = func(s string) bool { return s == "pkexec" }
	a := device{Name: "Example", Driver: "mt7921e", Package: "mt7xxx-firmware", Offer: true}
	if _, err := h.driverCandidate(a); err == nil {
		t.Fatal("non Fedora")
	}
	h.fedora = true
	spoof := a
	spoof.Package = "other"
	if _, err := h.driverCandidate(spoof); err == nil {
		t.Fatal("unknown firmware")
	}
	const good = "mt7xxx-firmware\t20261124-1.fc45\tnoarch\tupdates\n"
	for _, line := range []string{good, "", strings.Replace(good, "updates", "external", 1), strings.Replace(good, "noarch", "i686", 1), strings.Replace(good, "20261124", "--other", 1)} {
		h.run = func(cmd string, args ...string) (string, error) {
			if cmd != "dnf5" || !strings.Contains(strings.Join(args, " "), "--repo=fedora,updates --setopt=*.gpgcheck=1 repoquery") {
				t.Fatal(cmd, args)
			}
			return line, nil
		}
		v, err := h.driverCandidate(a)
		if (err == nil) != (line == good) || err == nil && v != "20261124-1.fc45" {
			t.Fatal(v, err)
		}
	}
}
func TestHardwareReboot(t *testing.T) {
	c := driverCheck{"a", "mt7xxx-firmware", "1", "device"}
	for _, test := range []struct{ boot, version, driver, msg string }{
		{"", "1", "mt7921e", "недоступны"}, {"a", "1", "mt7921e", "перезагрузки проверьте"}, {"b", "1", "mt7921e", "обнаружены"}, {"b", "2", "mt7921e", "изменилась"}, {"b", "1", "", "не подтверждена"},
	} {
		r := hardwareReport{boot: test.boot, Devices: []device{{Name: c.Device, Package: c.Package, Version: test.version, Driver: test.driver}}}
		r.confirm(c)
		if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], test.msg) {
			t.Fatal(r.Notes)
		}
	}
}
func TestWindowsHardware(t *testing.T) {
	h := inventoryHome(t)
	h.platform = "windows"
	h.has = func(s string) bool { return s == "powershell.exe" }
	h.run = func(cmd string, args ...string) (string, error) {
		if cmd != "powershell.exe" || !strings.Contains(args[len(args)-1], "Get-CimInstance") {
			t.Fatal(cmd, args)
		}
		return `{"items":[{"DeviceClass":"DISPLAY","DeviceName":"GPU","DriverVersion":"1"},{"DeviceClass":"PRINTER","DeviceName":"Printer"},{"DeviceClass":"UNKNOWN","DeviceName":"Other"}],"secure":false}`, nil
	}
	r := h.hardware()
	if r.Secure != "Выключен" || len(r.Devices) != 2 || r.Devices[0].Driver != "1" || r.Devices[1].Offer {
		t.Fatal(r)
	}
}

func TestSeveralFirmwareChecks(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	for _, item := range []driverCheck{{"previous", "old", "0", "device"}, {"a", "wifi", "1", "device"}, {"a", "gpu", "2", "video"}, {"a", "wifi", "3", "device"}} {
		if err := d.saveDriverCheck(item); err != nil {
			t.Fatal(err)
		}
	}
	var checks []driverCheck
	if err := readJSON(d.driverPath(), &checks); err != nil || len(checks) != 2 || checks[0].Package != "gpu" || checks[1].Version != "3" {
		t.Fatal(err, checks)
	}
}
