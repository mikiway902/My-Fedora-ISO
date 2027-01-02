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

type device struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Driver  string `json:"driver,omitempty"`
	Package string `json:"package,omitempty"`
	Version string `json:"version,omitempty"`
	State   string `json:"state"`
	Offer   bool   `json:"offer,omitempty"`
}
type hardwareReport struct {
	Devices  []device `json:"devices"`
	Platform string   `json:"platform"`
	Secure   string   `json:"secure"`
	Notes    []string `json:"notes,omitempty"`
	boot     string
}
type driverCheck struct{ Boot, Package, Version, Device string }

func bootFingerprint() string {
	if id := strings.TrimSpace(smallText("/proc/sys/kernel/random/boot_id")); id != "" {
		return digest([]byte(id))
	}
	return ""
}
func (d *desktop) driverPath() string { return filepath.Join(d.dir, "driver-check.json") }

// More than one firmware package may be installed before a reboot.
// Keep the most recent expected version for each package on that boot.
func (d *desktop) saveDriverCheck(next driverCheck) error {
	var checks []driverCheck
	if err := readJSON(d.driverPath(), &checks); err != nil {
		return err
	}
	checks = slices.DeleteFunc(checks, func(c driverCheck) bool {
		return c.Boot != next.Boot || c.Package == next.Package
	})
	return writeJSON(d.driverPath(), append(checks, next))
}

func (r *hardwareReport) confirm(c driverCheck) {
	if c.Package == "" {
		return
	}
	if c.Boot == "" || r.boot == "" {
		r.Notes = append(r.Notes, "Сведения о перезагрузке недоступны. Проверьте драйвер устройства и пакет "+c.Package+" вручную.")
		return
	}
	if c.Boot == r.boot {
		r.Notes = append(r.Notes, "После перезагрузки проверьте "+c.Package+" в этом разделе.")
		return
	}
	for _, dev := range r.Devices {
		if dev.Name == c.Device && dev.Package == c.Package && dev.Driver != "" && dev.Version != "" {
			if c.Version != dev.Version {
				r.Notes = append(r.Notes, "После перезагрузки версия "+dev.Package+" изменилась с "+c.Version+" на "+dev.Version+". Проверьте устройство вручную.")
				return
			}
			r.Notes = append(r.Notes, "После перезагрузки обнаружены драйвер "+dev.Driver+" и пакет "+dev.Package+" "+dev.Version+". Проверьте работу устройства.")
			return
		}
	}
	r.Notes = append(r.Notes, "После перезагрузки работа драйвера с "+c.Package+" не подтверждена.")
}

var firmwareFor = map[string]string{
	"amdgpu": "amd-gpu-firmware", "i915": "intel-gpu-firmware", "xe": "intel-gpu-firmware",
	"mt7921e": "mt7xxx-firmware", "mt7921u": "mt7xxx-firmware", "mt7925e": "mt7xxx-firmware",
	"ath10k_pci": "atheros-firmware", "ath11k_pci": "atheros-firmware", "ath12k_pci": "atheros-firmware",
}

func sysDevice(root, kind, name string) device {
	d := device{Kind: kind, Name: name}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		d.State = "Сведения об устройстве недоступны"
		return d
	}
	link, err := os.Readlink(filepath.Join(root, "driver"))
	switch {
	case os.IsNotExist(err):
		d.State = "Система не привязала драйвер к устройству"
	case err != nil:
		d.State = "Не удалось прочитать сведения о драйвере"
	default:
		d.Driver = filepath.Base(link)
		d.Package = firmwareFor[d.Driver]
	}
	return d
}
func secureState(raw string) string {
	switch {
	case strings.Contains(raw, "SecureBoot enabled"):
		return "Включён"
	case strings.Contains(raw, "SecureBoot disabled"):
		return "Выключен"
	default:
		return "Нет данных"
	}
}
func pciNames(raw string) map[string]string {
	names := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		addr, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if _, text, ok := strings.Cut(rest, "]: "); ok {
			names[addr] = text
		}
	}
	return names
}

var missingFW = regexp.MustCompile(`Direct firmware load for ([A-Za-z0-9._/-]+) failed with error -2`)

func (t target) hardware() hardwareReport {
	r := hardwareReport{Platform: t.platform + " · " + t.arch, Secure: "Нет данных", Devices: []device{}}
	if t.platform == "windows" {
		t.windowsHardware(&r)
		return r
	}
	if t.platform != "linux" {
		r.Notes = append(r.Notes, "Опрос оборудования недоступен на этой платформе.")
		return r
	}
	r.boot = bootFingerprint()
	if t.has("mokutil") {
		out, e := t.run("mokutil", "--sb-state")
		if e == nil {
			r.Secure = secureState(out)
		}
	}
	for _, line := range strings.Split(smallText("/proc/cpuinfo"), "\n") {
		k, v, _ := strings.Cut(line, ":")
		if strings.TrimSpace(k) == "model name" || strings.TrimSpace(k) == "Hardware" {
			r.Devices = append(r.Devices, device{Kind: "Процессор", Name: strings.TrimSpace(v), State: "Обнаружен системой"})
			break
		}
	}
	if len(r.Devices) == 0 {
		if model := strings.Trim(strings.TrimSpace(smallText("/sys/firmware/devicetree/base/model")), "\x00"); model != "" {
			r.Devices = append(r.Devices, device{Kind: "Платформа", Name: model, State: "Архитектура · " + t.arch})
		}
		r.Notes = append(r.Notes, "Название процессора недоступно.")
	}
	names := map[string]string{}
	if t.has("lspci") {
		if out, e := t.run("lspci", "-D", "-nn"); e == nil {
			names = pciNames(out)
		}
	}
	pci, _ := filepath.Glob("/sys/bus/pci/devices/*")
	for _, root := range pci {
		cls := strings.TrimSpace(smallText(filepath.Join(root, "class")))
		var kind string
		if strings.HasPrefix(cls, "0x03") {
			kind = "Видеокарта"
		} else if strings.HasPrefix(cls, "0x0280") {
			kind = "Сетевой контроллер"
		} else {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, "ieee80211")); err == nil {
			kind = "Wi-Fi"
		}
		addr := filepath.Base(root)
		name := names[addr]
		if name == "" {
			name = "PCI " + addr + " · " + strings.TrimSpace(smallText(filepath.Join(root, "vendor"))) + " " + strings.TrimSpace(smallText(filepath.Join(root, "device")))
		}
		r.Devices = append(r.Devices, sysDevice(root, kind, name))
	}
	wlan, _ := filepath.Glob("/sys/class/net/*/phy80211")
	for _, phy := range wlan {
		root := filepath.Join(filepath.Dir(phy), "device")
		real, _ := filepath.EvalSymlinks(root)
		if strings.Contains(real, "/pci") && strings.HasPrefix(strings.TrimSpace(smallText(filepath.Join(root, "class"))), "0x0280") {
			continue
		}
		r.Devices = append(r.Devices, sysDevice(root, "Wi-Fi", filepath.Base(filepath.Dir(phy))))
	}
	bt, _ := filepath.Glob("/sys/class/bluetooth/hci*")
	for _, root := range bt {
		r.Devices = append(r.Devices, sysDevice(filepath.Join(root, "device"), "Bluetooth", filepath.Base(root)))
	}
	if t.has("lpstat") {
		if out, e := t.run("lpstat", "-p"); e == nil {
			for _, line := range strings.Split(out, "\n") {
				fields := strings.Fields(line)
				if len(fields) > 1 && fields[0] == "printer" {
					r.Devices = append(r.Devices, device{Kind: "Принтер", Name: fields[1], Driver: "CUPS", State: "Настроена очередь печати"})
				}
			}
		} else {
			r.Notes = append(r.Notes, "Не удалось получить очереди CUPS. Возможно, принтеры не настроены.")
		}
	} else {
		r.Notes = append(r.Notes, "Для опроса принтеров нужна команда lpstat.")
	}
	var packages map[string]string
	if t.fedora {
		if versions, e := rpmVersions(t.run); e == nil {
			packages = versions
		}
	}
	r.classify(t.fedora, packages)
	if t.has("journalctl") {
		out, e := t.run("journalctl", "-k", "-b", "--no-pager", "-o", "cat", "-n", "50", "--grep=Direct firmware load for .* failed with error -2")
		if e == nil {
			var files []string
			for _, m := range missingFW.FindAllStringSubmatch(out, 50) {
				if !slices.Contains(files, m[1]) {
					files = append(files, m[1])
				}
			}
			if len(files) > 0 {
				r.Notes = append(r.Notes, "Ядро не нашло файлы прошивки при загрузке. Возможен переход к запасной версии · "+strings.Join(files, ", "))
			}
		} else {
			r.Notes = append(r.Notes, "В доступной части журнала нет подтверждённых сообщений о недостающих прошивках.")
		}
	} else {
		r.Notes = append(r.Notes, "Журнал загрузки недоступен. Наличие файлов прошивки не проверялось.")
	}
	return r
}
func (r *hardwareReport) classify(fedora bool, packages map[string]string) {
	for i := range r.Devices {
		a := &r.Devices[i]
		if a.State != "" {
			continue
		}
		switch {
		case a.Driver == "":
			a.State = "Драйвер не привязан или сведения недоступны"
		case a.Package == "" || firmwareFor[a.Driver] != a.Package || !fedora:
			a.State = "Драйвер активен. Автоматический подбор пакета недоступен"
			a.Package = ""
		case packages == nil:
			a.State = "Не удалось проверить пакеты RPM"
		case packages[a.Package] != "":
			a.State = "Драйвер активен, пакет установлен"
			a.Version = packages[a.Package]
		default:
			a.State = "Пакет прошивки отсутствует. Устройство может использовать другую прошивку"
			a.Offer = true
		}
	}
}
func (t target) windowsHardware(r *hardwareReport) {
	if !t.has("powershell.exe") {
		r.Notes = append(r.Notes, "Для проверки нужен PowerShell.")
		return
	}
	const script = `$ErrorActionPreference='Stop'
[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)
$items=@(Get-CimInstance Win32_PnPSignedDriver | Where-Object { $_.DeviceClass -in 'DISPLAY','NET','BLUETOOTH','PRINTER','PROCESSOR' } | Select-Object DeviceClass,DeviceName,DriverVersion -Unique)
$sb=try { Confirm-SecureBootUEFI } catch { $null }
ConvertTo-Json -Compress -Depth 4 -InputObject @{items=$items;secure=$sb}`
	var data struct {
		Items  []struct{ DeviceClass, DeviceName, DriverVersion string }
		Secure *bool
	}
	raw, e := t.run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	if e != nil || json.Unmarshal([]byte(raw), &data) != nil {
		r.Notes = append(r.Notes, "Сведения Windows об устройствах недоступны.")
		return
	}
	if data.Secure != nil {
		r.Secure = map[bool]string{true: "Включён", false: "Выключен"}[*data.Secure]
	}
	for _, x := range data.Items {
		kind := map[string]string{"DISPLAY": "Видеокарта", "NET": "Сеть и Wi-Fi", "BLUETOOTH": "Bluetooth", "PRINTER": "Принтер", "PROCESSOR": "Процессор"}[strings.ToUpper(x.DeviceClass)]
		if kind != "" && x.DeviceName != "" {
			r.Devices = append(r.Devices, device{Kind: kind, Name: x.DeviceName, Driver: x.DriverVersion, State: "Проверяйте драйверы через Центр обновления Windows"})
		}
	}
}

func (t target) driverCandidate(a device) (string, error) {
	if t.platform != "linux" || t.linuxArch() == "" || !t.fedora || t.nativeSource() != "rpm" || !a.Offer || a.Package == "" || firmwareFor[a.Driver] != a.Package || !t.has("pkexec") {
		return "", fmt.Errorf("установка прошивки недоступна на этой системе")
	}
	out, err := t.run("dnf5", "-q", "--repo=fedora,updates", "--setopt=*.gpgcheck=1", "repoquery", "--available", "--arch=noarch", "--latest-limit=1", "--queryformat", "%{name}\t%{evr}\t%{arch}\t%{repoid}\n", a.Package)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) == 4 && f[0] == a.Package && safePackage.MatchString(f[1]) && f[2] == "noarch" && (f[3] == "fedora" || f[3] == "updates") {
			return f[1], nil
		}
	}
	return "", fmt.Errorf("нет подходящего пакета в fedora или updates")
}
func (t target) driverPlan(d *desktop, deviceName, pkg string) (*copyPlan, error) {
	lookup := func() (device, error) {
		for _, a := range t.hardware().Devices {
			if a.Name == deviceName && a.Package == pkg && a.Offer {
				return a, nil
			}
		}
		return device{}, fmt.Errorf("устройство или пакет изменились, повторите проверку")
	}
	a, err := lookup()
	if err != nil {
		return nil, err
	}
	version, err := t.driverCandidate(a)
	if err != nil {
		return nil, err
	}
	var nonce [24]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	spec := a.Package + "-" + version + ".noarch"
	plan := &copyPlan{Token: hex.EncodeToString(nonce[:]), expires: time.Now().Add(10 * time.Minute), Steps: []string{a.Kind + " · " + a.Name, "Fedora · fedora / updates · проверка подписи RPM", spec, "Потребуются права администратора. DNF может добавить зависимости. После установки сохраните работу и перезагрузитесь вручную. Настройки Secure Boot останутся прежними."}, event: historyEntry{Title: a.Package, Action: "Прошивка", Source: "Fedora · DNF5", After: version}}
	plan.execute = func() (string, error) {
		current, e := lookup()
		if e != nil || current != a {
			return "", fmt.Errorf("устройство изменилось")
		}
		if v, e := t.driverCandidate(current); e != nil || v != version {
			return "", fmt.Errorf("состав репозитория изменился")
		}
		if _, e = t.run("/usr/bin/pkexec", "/usr/bin/dnf5", "-y", "--repo=fedora,updates", "--setopt=*.gpgcheck=1", "install", spec); e != nil {
			return "", e
		}
		installed, e := rpmVersions(t.run)
		if e != nil || installed[a.Package] != version {
			return "", fmt.Errorf("RPM не подтвердил версию прошивки")
		}
		if e = d.saveDriverCheck(driverCheck{bootFingerprint(), a.Package, version, a.Name}); e != nil {
			return "", fmt.Errorf("пакет установлен, запись проверки не сохранена · %w", e)
		}
		return "Пакет установлен. После перезагрузки откройте «Оборудование» для проверки.", nil
	}
	return plan, nil
}
func (s *session) hardwareAPI(w http.ResponseWriter, r *http.Request, endpoint string) {
	if s.desktop == nil {
		http.Error(w, "busy", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out := json.NewEncoder(w)
	t := host(s.run)
	if endpoint == "hardware" {
		if !s.hardwareScan.TryLock() {
			http.Error(w, "busy", http.StatusConflict)
			return
		}
		defer s.hardwareScan.Unlock()
		report := t.hardware()
		if t.rebootRequired() {
			report.Notes = append(report.Notes, "Система рекомендует перезагрузку. Сохраните работу и перезагрузите компьютер в удобное время.")
		}
		var checks []driverCheck
		if readJSON(s.desktop.driverPath(), &checks) == nil {
			for _, c := range checks {
				report.confirm(c)
			}
		} else {
			report.Notes = append(report.Notes, "Не удалось прочитать список прошивок для проверки после перезагрузки.")
		}
		out.Encode(report)
		return
	}
	if !s.busy.TryLock() {
		http.Error(w, "busy", http.StatusConflict)
		return
	}
	defer s.busy.Unlock()
	s.copyPlan = nil
	var q struct{ Name, Package string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
		http.Error(w, "invalid", 400)
		return
	}
	p, err := t.driverPlan(s.desktop, q.Name, q.Package)
	if err != nil {
		out.Encode(map[string]string{"error": err.Error()})
		return
	}
	s.copyPlan = p
	out.Encode(p)
}
