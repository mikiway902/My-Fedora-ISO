package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"github.com/ebitengine/purego"
)

// Load only one GTK major version in the process. Resolving symbols from
// WebKit's dependency tree also works without GTK development packages.
type webkit struct {
	lib  uintptr
	gtk4 bool
}

func loadWebKit() (webkit, error) {
	for _, candidate := range []struct {
		name string
		gtk4 bool
	}{
		{"libwebkitgtk-6.0.so.4", true},
		{"libwebkit2gtk-4.1.so.0", false},
	} {
		lib, err := purego.Dlopen(candidate.name, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err == nil {
			return webkit{lib, candidate.gtk4}, nil
		}
	}
	return webkit{}, fmt.Errorf("Для окна My Fedora нужен WebKitGTK 6.0 или 4.1. В Fedora установите webkitgtk6.0, в Debian или Ubuntu — libwebkit2gtk-4.1-0")
}

// Each binding uses the C signature of the corresponding GTK/WebKit function.
func bind[F any](w webkit, name string) F {
	var fn F
	purego.RegisterLibFunc(&fn, w.lib, name)
	return fn
}

func (w webkit) connect(object uintptr, signal string, callback, data uintptr) {
	connect := bind[func(uintptr, string, uintptr, uintptr, uintptr, uint32) uintptr](w, "g_signal_connect_data")
	connect(object, signal, callback, data, 0, 0)
}

func (w webkit) init() bool {
	bind[func(string)](w, "g_set_prgname")("my-fedora")
	bind[func(string)](w, "g_set_application_name")("My Fedora")
	if w.gtk4 {
		return bind[func() int32](w, "gtk_init_check")() != 0
	}
	return bind[func(uintptr, uintptr) int32](w, "gtk_init_check")(0, 0) != 0
}

func openWindow(address string, s *session) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w, err := loadWebKit()
	if err != nil {
		return err
	}
	if !w.init() {
		return fmt.Errorf("не удалось подключиться к графическому сеансу. Запустите My Fedora с рабочего стола")
	}
	loop := bind[func(uintptr, int32) uintptr](w, "g_main_loop_new")(0, 0)
	quit := bind[func(uintptr)](w, "g_main_loop_quit")
	defer bind[func(uintptr)](w, "g_main_loop_unref")(loop)
	var window uintptr
	if w.gtk4 {
		window = bind[func() uintptr](w, "gtk_window_new")()
	} else {
		window = bind[func(int32) uintptr](w, "gtk_window_new")(0)
	}
	header := bind[func() uintptr](w, "gtk_header_bar_new")()
	if !w.gtk4 {
		bind[func(uintptr, int32)](w, "gtk_header_bar_set_show_close_button")(header, 1)
	}
	bind[func(uintptr, uintptr)](w, "gtk_window_set_titlebar")(window, header)
	title := bind[func(uintptr, string)](w, "gtk_window_set_title")
	title(window, "My Fedora")
	bind[func(uintptr, int32, int32)](w, "gtk_window_set_default_size")(window, 1160, 780)
	view := bind[func() uintptr](w, "webkit_web_view_new")()
	present := bind[func(uintptr)](w, "gtk_window_present")
	visible := bind[func(uintptr, int32)](w, "gtk_widget_set_visible")
	closeWindow := func() int32 {
		if s.toTray() {
			visible(window, 0)
			return 1
		}
		if s.installing.Load() {
			bind[func(uintptr)](w, "gtk_widget_error_bell")(window)
			return 1
		}
		quit(loop)
		return 0
	}
	if w.gtk4 {
		bind[func(uintptr, uintptr)](w, "gtk_window_set_child")(window, view)
		w.connect(window, "close-request", purego.NewCallback(func(_, _ uintptr) int32 { return closeWindow() }), 0)
	} else {
		bind[func(uintptr, uintptr)](w, "gtk_container_add")(window, view)
		w.connect(window, "delete-event", purego.NewCallback(func(_, _, _ uintptr) int32 { return closeWindow() }), 0)
	}
	w.profileDownloads(window, view, s)
	// The catalog has no navigation or page actions outside the app.
	w.connect(view, "context-menu", purego.NewCallback(func(_, _, _, _, _ uintptr) int32 { return 1 }), 0)
	// D-Bus and HTTP callbacks run outside GTK. Queue work on its main loop.
	idle := bind[func(uintptr, uintptr) uint32](w, "g_idle_add")
	event := purego.NewCallback(func(value uintptr) int32 {
		if windowAction(value) == quitApp && !s.installing.Load() {
			quit(loop)
		} else {
			present(window)
		}
		return 0
	})
	hidden := s.windowReady(func(action windowAction) { idle(event, uintptr(action)) })
	bind[func(uintptr, string)](w, "webkit_web_view_load_uri")(view, address)
	if !w.gtk4 {
		bind[func(uintptr)](w, "gtk_widget_show_all")(header)
		visible(view, 1)
	}
	if !hidden {
		present(window)
	}
	bind[func(uintptr)](w, "g_main_loop_run")(loop)
	return nil
}

func reportError(err error) {
	fmt.Fprintln(os.Stderr, err)
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		_ = exec.Command("notify-send", "--app-name=My Fedora", "--", "My Fedora", err.Error()).Run()
	}
}

// Give the profile download a real Save As dialog. GTK 4/WebKit 6 use
// a network session and local paths, GTK 3/WebKit 4.1 a context and file URIs.
func (w webkit) profileDownloads(window, view uintptr, s *session) {
	const (
		saveAction = 1
		accept     = -3
	)
	network, pathGetter := "webkit_web_view_get_context", "g_file_get_uri"
	if w.gtk4 {
		network, pathGetter = "webkit_web_view_get_network_session", "g_file_get_path"
	}
	owner := bind[func(uintptr) uintptr](w, network)(view)
	ref := bind[func(uintptr) uintptr](w, "g_object_ref")
	unref := bind[func(uintptr)](w, "g_object_unref")
	cancel := bind[func(uintptr)](w, "webkit_download_cancel")
	response := purego.NewCallback(func(dialog uintptr, result int32, download uintptr) {
		defer unref(download)
		defer unref(dialog)
		defer bind[func(uintptr)](w, "gtk_native_dialog_destroy")(dialog)
		if result != accept {
			cancel(download)
			return
		}
		file := bind[func(uintptr) uintptr](w, "gtk_file_chooser_get_file")(dialog)
		if file == 0 {
			cancel(download)
			return
		}
		defer unref(file)
		dest := bind[func(uintptr) uintptr](w, pathGetter)(file)
		if dest == 0 {
			cancel(download)
			return
		}
		defer bind[func(uintptr)](w, "g_free")(dest)
		bind[func(uintptr, int32)](w, "webkit_download_set_allow_overwrite")(download, 1)
		bind[func(uintptr, uintptr)](w, "webkit_download_set_destination")(download, dest)
	})
	decide := purego.NewCallback(func(download, _, _ uintptr) int32 {
		create := bind[func(string, uintptr, int32, string, string) uintptr](w, "gtk_file_chooser_native_new")
		dialog := create("Сохранить профиль", window, saveAction, "Сохранить", "Отмена")
		bind[func(uintptr, string)](w, "gtk_file_chooser_set_current_name")(dialog, "my-fedora.json")
		if !w.gtk4 {
			bind[func(uintptr, int32)](w, "gtk_file_chooser_set_do_overwrite_confirmation")(dialog, 1)
		}
		bind[func(uintptr, int32)](w, "gtk_native_dialog_set_modal")(dialog, 1)
		w.connect(dialog, "response", response, ref(download))
		bind[func(uintptr)](w, "gtk_native_dialog_show")(dialog)
		return 1
	})
	finished := purego.NewCallback(func(_, _ uintptr) { s.saving.Store(false) })
	w.connect(owner, "download-started", purego.NewCallback(func(_, download, _ uintptr) {
		s.saving.Store(true)
		w.connect(download, "finished", finished, 0)
		w.connect(download, "decide-destination", decide, 0)
	}), 0)
}
