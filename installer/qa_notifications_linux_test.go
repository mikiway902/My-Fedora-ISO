package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// Receive real notify-send messages on a private session bus. No desktop
// notification service or other user's session is used by this test.
type qaNotices struct{ messages chan string }

func (q *qaNotices) GetCapabilities() ([]string, *dbus.Error) {
	return []string{"body"}, nil
}
func (q *qaNotices) GetServerInformation() (string, string, string, string, *dbus.Error) {
	return "My Fedora QA", "QA", "1.0", "1.2", nil
}
func (q *qaNotices) Notify(app string, previous uint32, icon, summary, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	q.messages <- app + " " + summary + " " + body
	return 1, nil
}

func TestPrivateNotificationBus(t *testing.T) {
	switch os.Getenv("MY_FEDORA_QA_NOTIFICATIONS") {
	case "1":
		cmd := exec.Command("dbus-run-session", "--", os.Args[0], "-test.v", "-test.run=^TestPrivateNotificationBus$")
		cmd.Env = append(os.Environ(), "MY_FEDORA_QA_NOTIFICATIONS=child", "QA_PARENT_BUS="+os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		} else {
			t.Log(strings.TrimSpace(string(out)))
		}
		return
	case "child":
		if os.Getenv("QA_PARENT_BUS") == os.Getenv("DBUS_SESSION_BUS_ADDRESS") || os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
			t.Fatal("private session bus is required")
		}
	default:
		t.Skip("requires dbus-run-session and notify-send")
	}
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	const name = "org.freedesktop.Notifications"
	receiver := &qaNotices{messages: make(chan string, 10)}
	if err = bus.Export(receiver, dbus.ObjectPath("/org/freedesktop/Notifications"), name); err != nil {
		t.Fatal(err)
	}
	if reply, e := bus.RequestName(name, dbus.NameFlagDoNotQueue); e != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal("not a fresh bus", e)
	}
	d := desktop{installed: true, prefs: preferences{Notifications: true}}
	check := func(contains string) {
		t.Helper()
		select {
		case got := <-receiver.messages:
			if !strings.Contains(got, contains) || !strings.Contains(got, "My Fedora") {
				t.Fatal(got)
			}
			t.Log("received", got)
		case <-time.After(4 * time.Second):
			t.Fatal("no system notification")
		}
	}
	report := updateReport{Reboot: true}
	d.notifyReport(report)
	check("перезагрузку")
	d.notifyReport(report)
	d.notifyReport(updateReport{Deferred: []string{"Application"}})
	check("Закройте")
	d.notifyReport(updateReport{Applied: []string{"Application"}})
	check("Успешно")
	d.notifyReport(updateReport{Errors: []string{"private detail"}})
	check("недоступны")
	d.notifyReport(updateReport{Items: []component{{Title: "Application", Key: "reviewed", Next: "3"}}})
	check("Доступно")
	d.prefs.Notifications = false
	d.notifyReport(report)
	select {
	case msg := <-receiver.messages:
		t.Fatal("duplicate/disabled notification", msg)
	case <-time.After(350 * time.Millisecond):
	}
}
