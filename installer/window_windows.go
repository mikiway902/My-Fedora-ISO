package main

import (
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")

func reportError(err error) {
	fmt.Fprintln(os.Stderr, err)
	message, _ := windows.UTF16PtrFromString(err.Error())
	title, _ := windows.UTF16PtrFromString("My Fedora")
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), 0x10)
}

func openWindow(address string, s *session) error {
	if version, err := webviewloader.GetInstalledVersion(); err != nil || version == "" {
		return fmt.Errorf("Для запуска My Fedora установите Microsoft Edge WebView2 Runtime с сайта Microsoft")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	metrics := user32.NewProc("GetSystemMetrics")
	screenW, _, _ := metrics.Call(0)
	screenH, _, _ := metrics.Call(1)
	view := webview.NewWithOptions(webview.WebViewOptions{
		DataPath: filepath.Join(cache, "My Fedora", "WebView2"), AutoFocus: true,
		WindowOptions: webview.WindowOptions{Title: "My Fedora", Width: min(1160, uint(screenW)*9/10), Height: min(800, uint(screenH)*9/10), Center: true},
	})
	if view == nil {
		return fmt.Errorf("не удалось открыть окно My Fedora. Проверьте Microsoft Edge WebView2 Runtime")
	}
	defer view.Destroy()
	view.SetSize(540, 430, webview.HintMin)
	hwnd := uintptr(view.Window())
	show := user32.NewProc("ShowWindow")
	present := func() {
		show.Call(hwnd, 9)
		user32.NewProc("SetForegroundWindow").Call(hwnd)
	}
	// Do not discard the installation queue when the user clicks the title-bar X.
	controls := windows.NewLazySystemDLL("comctl32.dll")
	next := controls.NewProc("DefSubclassProc")
	closeGuard := windows.NewCallback(func(hwnd, msg, wp, lp, id, data uintptr) uintptr {
		const wmClose = 0x10
		if msg == wmClose && s.toTray() {
			show.Call(hwnd, 0)
			return 0
		}
		if msg == wmClose && s.installing.Load() {
			user32.NewProc("MessageBeep").Call(0x30)
			return 0
		}
		result, _, _ := next.Call(hwnd, msg, wp, lp)
		return result
	})
	controls.NewProc("SetWindowSubclass").Call(uintptr(view.Window()), closeGuard, 1, 0)
	hidden := s.windowReady(func(action windowAction) {
		view.Dispatch(func() {
			if action == quitApp && !s.installing.Load() {
				view.Terminate()
				return
			}
			present()
		})
	})
	if hidden {
		show.Call(hwnd, 0)
	}
	view.Navigate(address)
	view.Run()
	return nil
}
