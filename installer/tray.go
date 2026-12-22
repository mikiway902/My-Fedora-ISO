package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"time"

	"fyne.io/systray"
)

// Match the stacked layers in the editor's wordmark. Windows expects an ICO.
func appIcon() []byte {
	im := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			dx, dy := max(x-32, 32-x), max(y-32, 32-y)
			a, b := max(0, dx-18), max(0, dy-18)
			if a*a+b*b > 14*14 {
				continue
			}
			c := color.RGBA{69, 88, 216, 255}
			if dx <= 21 {
				for _, v := range []int{13 + dx/2, 33 - dx/2, 42 - dx/2, 51 - dx/2} {
					if y >= v-2 && y <= v+1 {
						c = color.RGBA{255, 255, 255, 255}
					}
				}
			}
			im.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, im)
	if runtime.GOOS != "windows" {
		return buf.Bytes()
	}
	header := []byte{0, 0, 1, 0, 1, 0, 64, 64, 0, 0, 1, 0, 32, 0, 0, 0, 0, 0, 22, 0, 0, 0}
	binary.LittleEndian.PutUint32(header[14:], uint32(buf.Len()))
	return append(header, buf.Bytes()...)
}

func (s *session) startTray() {
	d := s.desktop
	d.startOnce.Do(func() {
		for !trayHost() {
			select {
			case <-d.done:
				return
			case <-time.After(5 * time.Second):
			}
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		systray.SetOnTapped(func() { d.dispatch(showApp) })
		systray.Run(func() {
			systray.SetIcon(appIcon())
			systray.SetTooltip("My Fedora")
			open := systray.AddMenuItem("Открыть My Fedora", "")
			check := systray.AddMenuItem("Проверить обновления", "")
			systray.AddSeparator()
			exit := systray.AddMenuItem("Выйти", "")
			d.tray.Store(true)
			go func() {
				previous := "My Fedora"
				tick := time.NewTicker(5 * time.Second)
				defer tick.Stop()
				for {
					select {
					case <-d.done:
						systray.Quit()
						return
					case <-open.ClickedCh:
						d.dispatch(showApp)
					case <-exit.ClickedCh:
						d.dispatch(quitApp)
					case <-check.ClickedCh:
						d.mu.Lock()
						d.openUpdates = true
						_ = s.beginUpdates(false, updateRequest{}, false)
						d.mu.Unlock()
						d.dispatch(showApp)
					case <-tick.C:
						d.mu.Lock()
						title := "My Fedora"
						if d.running != "" {
							title += " · " + d.running
						} else if n := len(d.result.Items); n > 0 {
							title += fmt.Sprintf(" · Обновлений %d", n)
						}
						d.mu.Unlock()
						if title != previous {
							systray.SetTooltip(title)
							previous = title
						}
						available := trayHost()
						if d.tray.Swap(available) && !available {
							d.dispatch(showApp)
						}
					}
				}
			}()
		}, func() { d.tray.Store(false) })
	})
}

// A missing tray must never strand a hidden application at login.
func (s *session) windowReady(dispatch func(windowAction)) bool {
	d := s.desktop
	if d == nil {
		return false
	}
	d.mu.Lock()
	d.dispatch = dispatch
	installed := d.installed
	d.mu.Unlock()
	if installed {
		go s.startTray()
	}
	go s.schedule()
	if !d.background {
		return false
	}
	for i := 0; i < 60 && !d.tray.Load(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return s.toTray()
}
func (s *session) toTray() bool {
	d := s.desktop
	if d == nil || !d.tray.Load() {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.prefs.ToTray
}
