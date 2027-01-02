package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAppImageRollback(t *testing.T) {
	for _, scenario := range []string{"ok", "changed", "changed-current", "symlink", "unowned"} {
		t.Run(scenario, func(t *testing.T) {
			h := inventoryHome(t)
			path := filepath.Join(h.home, "Applications", "localsend.AppImage")
			stage := path + ".new"
			inventoryFile(t, path, "old")
			inventoryFile(t, stage, "new")
			old := receipt{"appimage", "present", "1.18.0", digest([]byte("old"))}
			next := receipt{"appimage", "present", "1.19.1", digest([]byte("new"))}
			key := "extra:localsend"
			if scenario != "unowned" {
				if err := saveReceipt(key, "appimage", "present", artifact{Version: old.Version, SHA256: old.SHA256}); err != nil {
					t.Fatal(err)
				}
			}
			err := swapImage(key, path, stage, old, next)
			if scenario == "unowned" {
				if err == nil || smallText(path) != "old" {
					t.Fatal("overwrote unowned", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			apps := h.installedApps()
			if len(apps.Items) != 1 || !slices.Contains(apps.Items[0].Actions, "rollback") {
				t.Fatal(apps)
			}
			a := apps.Items[0]
			plan, err := h.prepareCopy(copyRequest{Ref: a.Ref, Action: "rollback"})
			if err != nil {
				t.Fatal(err)
			}
			_, file, err := previousImage(a)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "changed" {
				inventoryFile(t, file, "damaged")
			}
			if scenario == "changed-current" {
				inventoryFile(t, path, "edited")
			}
			if scenario == "symlink" {
				if err = os.Remove(file); err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink(path, file); err != nil {
					t.Fatal(err)
				}
			}
			_, err = plan.execute()
			if scenario != "ok" {
				if err == nil || scenario == "changed-current" && smallText(path) != "edited" || scenario != "changed-current" && smallText(path) != "new" {
					t.Fatal("unsafe rollback", err)
				}
				return
			}
			if err != nil || smallText(path) != "old" {
				t.Fatal(err)
			}
			if after, e := managedReceipt(key, path); e != nil || after != old {
				t.Fatal(after, e)
			}
			current := h.installedApps().Items[0]
			if slices.Contains(current.Actions, "rollback") {
				t.Fatal("offered forward as rollback")
			}
			dir := previousDir(path, key)
			foreign := filepath.Join(dir, "personal")
			inventoryFile(t, foreign, "untouched")
			uninstall, e := h.prepareCopy(copyRequest{Ref: current.Ref, Action: "remove"})
			if e != nil || !strings.Contains(strings.Join(uninstall.Steps, " "), next.SHA256) {
				t.Fatal(uninstall, e)
			}
			if _, e := uninstall.execute(); e != nil {
				t.Fatal(e)
			}
			for _, f := range []string{path, filepath.Join(dir, next.SHA256), filepath.Join(dir, "previous.json")} {
				if _, err := os.Lstat(f); !os.IsNotExist(err) {
					t.Fatal("left over", f, err)
				}
			}
			if smallText(foreign) != "untouched" {
				t.Fatal("foreign file removed")
			}
		})
	}
}
