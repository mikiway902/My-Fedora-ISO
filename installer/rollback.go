package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Keep one verified predecessor next to the AppImage. Paths are derived from
// the catalog and digest. A receipt can never nominate an arbitrary file.
func previousDir(path, key string) string {
	return filepath.Join(filepath.Dir(path), ".my-fedora-previous", digest([]byte(key)))
}
func savedAppImage(a installedCopy) (receipt, string, error) {
	dir := previousDir(a.Path, a.Key)
	marker := filepath.Join(dir, "previous.json")
	if real, err := filepath.EvalSymlinks(marker); !a.managed || err != nil || real != marker {
		return receipt{}, "", fmt.Errorf("нет проверенной копии AppImage")
	}
	st, err := os.Lstat(marker)
	var old receipt
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 ||
		readJSON(marker, &old) != nil || old.Source != "appimage" || old.Installed != "present" ||
		!backupID.MatchString(old.SHA256) || old.SHA256 == a.build || old.Version == "" {
		return receipt{}, "", fmt.Errorf("нет проверенной копии AppImage")
	}
	file := filepath.Join(dir, old.SHA256)
	if hash, err := fileDigest(file); err != nil || hash != old.SHA256 {
		return receipt{}, "", fmt.Errorf("предыдущая копия AppImage повреждена")
	}
	return old, file, nil
}

func previousImage(a installedCopy) (receipt, string, error) {
	old, file, err := savedAppImage(a)
	if err != nil || !newerRelease(a.Version, old.Version) {
		return receipt{}, "", fmt.Errorf("нет проверенной предыдущей версии AppImage")
	}
	return old, file, nil
}

// Remove exactly the reviewed, verified fallback on explicit uninstall.
// Never remove an entire directory or follow substituted symlinks.
func removeSavedAppImage(a installedCopy, expected receipt) error {
	old, file, err := savedAppImage(a)
	if err != nil || old != expected {
		return fmt.Errorf("резервная копия изменилась и оставлена на месте")
	}
	dir := filepath.Dir(file)
	if err = os.Remove(file); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(dir, "previous.json")); err != nil {
		return err
	}
	_ = os.Remove(dir)
	_ = os.Remove(filepath.Dir(dir))
	return nil
}

func managedReceipt(key, path string) (receipt, error) {
	var all map[string]receipt
	if err := readJSON(receiptPath(), &all); err != nil {
		return receipt{}, err
	}
	rec := all[key]
	hash, err := fileDigest(path)
	if err != nil || rec.Source != "appimage" || hash != rec.SHA256 || !backupID.MatchString(hash) {
		return receipt{}, fmt.Errorf("AppImage изменён или нет подтверждённой записи об установке")
	}
	return rec, nil
}

func swapImage(key, dest, file string, old, next receipt) error {
	if hash, err := fileDigest(file); err != nil || hash != next.SHA256 || !backupID.MatchString(hash) || !executable(file) {
		return fmt.Errorf("не подтверждён новый AppImage")
	}
	if live, err := managedReceipt(key, dest); err != nil || live != old {
		return fmt.Errorf("установленный AppImage изменился")
	}
	// Reinstalling the exact same version must preserve the older fallback.
	if old.SHA256 == next.SHA256 {
		if old.Version != next.Version {
			return fmt.Errorf("одинаковый файл обозначен разными версиями")
		}
		return os.Rename(file, dest)
	}
	dir := previousDir(dest, key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return fmt.Errorf("путь резервной копии изменился")
	}
	backup := filepath.Join(dir, old.SHA256)
	marker := filepath.Join(dir, "previous.json")
	var expired receipt
	if err := readJSON(marker, &expired); err != nil {
		return err
	}
	if err := os.Link(dest, backup); err != nil && !os.IsExist(err) {
		return err
	}
	if hash, err := fileDigest(backup); err != nil || hash != old.SHA256 {
		return fmt.Errorf("не удалось сохранить предыдущий AppImage")
	}
	if err := writeJSON(marker, old); err != nil {
		return err
	}
	if hash, err := fileDigest(dest); err != nil || hash != old.SHA256 {
		return fmt.Errorf("AppImage изменился перед заменой")
	}
	if err := os.Rename(file, dest); err != nil {
		return err
	}
	if hash, err := fileDigest(dest); err != nil || hash != next.SHA256 {
		return fmt.Errorf("проверка после замены не пройдена. Предыдущий файл сохранён в %s", dir)
	}
	if err := saveReceipt(key, "appimage", "present", artifact{Version: next.Version, SHA256: next.SHA256}); err != nil {
		if hash, e := fileDigest(dest); e == nil && hash == next.SHA256 && os.Rename(backup, dest) == nil {
			return fmt.Errorf("не удалось записать версию. Исходный файл возвращён · %w", err)
		}
		return fmt.Errorf("не удалось сохранить запись. Предыдущий файл остался в %s · %w", dir, err)
	}
	if expired.Source == "appimage" && backupID.MatchString(expired.SHA256) && expired.SHA256 != old.SHA256 {
		path := filepath.Join(dir, expired.SHA256)
		if sum, err := fileDigest(path); err == nil && sum == expired.SHA256 {
			_ = os.Remove(path)
		}
	}
	return nil
}
func (t target) rollbackChange(a installedCopy) (copyChange, error) {
	prev, file, err := previousImage(a)
	if err != nil {
		return copyChange{}, err
	}
	live, err := managedReceipt(a.Key, a.Path)
	if err != nil {
		return copyChange{}, err
	}
	return copyChange{description: "Вернуть AppImage " + a.Version + " → " + prev.Version + " · SHA256 " + prev.SHA256 + ". Старые версии могут содержать исправленные позже ошибки.", run: func() error {
		check, path, err := previousImage(a)
		if err != nil || prev != check || file != path {
			return fmt.Errorf("резервная копия изменилась, повторите проверку")
		}
		tmp, err := os.MkdirTemp(filepath.Dir(a.Path), ".restore-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		stage := filepath.Join(tmp, "verified")
		if err = os.Link(file, stage); err != nil {
			return err
		}
		change := func() (string, error) { return "", swapImage(a.Key, a.Path, stage, live, prev) }
		if a.Key == dshKey {
			_, err = t.guardDSH(prev.Version, change)
		} else {
			_, err = change()
		}
		return err
	}, matches: func(b installedCopy) bool {
		return b.managed && b.Path == a.Path && b.build == prev.SHA256 && b.Version == prev.Version
	}}, nil
}
