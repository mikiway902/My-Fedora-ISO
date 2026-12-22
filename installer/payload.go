package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed data
var assets embed.FS

type artifact struct{ URL, SHA256, Version string }

type recipes struct {
	DSHManual map[string]string
	Windows   map[string]string
	PI        map[string]artifact
	DSH       map[string]string
	Packages  map[string]artifact
}

func readRecipes() (recipes, error) {
	r := recipes{Packages: make(map[string]artifact)}
	for name, dst := range map[string]any{"plugins.json": &r, "winget.json": &r.Windows} {
		raw, err := assets.ReadFile("data/" + name)
		if err != nil {
			return r, err
		}
		if err = json.Unmarshal(raw, dst); err != nil {
			return r, err
		}
	}
	for _, name := range []string{"vendor-flatpaks.tsv", "releases.tsv"} {
		raw, err := assets.ReadFile("data/" + name)
		if os.IsNotExist(err) {
			continue
		} // source-only build without ISO payload
		if err != nil {
			return r, err
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			f := strings.Split(line, "\t")
			if (len(f) != 3 && len(f) != 4) || len(f[len(f)-1]) != 64 || !strings.HasPrefix(f[len(f)-2], "https://") {
				return r, fmt.Errorf("invalid %s", name)
			}
			r.Packages[f[0]] = artifact{URL: f[len(f)-2], SHA256: f[len(f)-1]}
			if len(f) == 4 {
				a := r.Packages[f[0]]
				a.Version = f[1]
				r.Packages[f[0]] = a
			}
		}
	}
	return r, nil
}

func verifyCopy(dst io.Writer, src io.Reader, expected string) error {
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), src); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return fmt.Errorf("SHA256 не совпадает. Установка отменена")
	}
	return nil
}

func secureRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" || len(via) > 8 {
		return fmt.Errorf("небезопасное перенаправление")
	}
	return nil
}

// Download to a private, disposable directory. Nothing consumes unverified bytes.
func download(a artifact, dest string) error {
	client := http.Client{Timeout: 20 * time.Minute, CheckRedirect: secureRedirect}
	if !strings.HasPrefix(a.URL, "https://") || len(a.SHA256) != 64 {
		return fmt.Errorf("нет проверенного источника")
	}
	res, err := client.Get(a.URL)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("ошибка загрузки: %s", res.Status)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = verifyCopy(f, res.Body, a.SHA256)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func temporary(fn func(string) (string, error)) (string, error) {
	dir, err := os.MkdirTemp("", "my-fedora-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	return fn(dir)
}

func bundleInstall(id string, a artifact, run runner) (string, error) {
	return temporary(func(dir string) (string, error) {
		file := filepath.Join(dir, "app.flatpak")
		if err := download(a, file); err != nil {
			return "", err
		}
		if err := ensureFlathub(run); err != nil {
			return "", err
		}
		if _, err := run("flatpak", "install", "--user", "--noninteractive", file); err != nil {
			return "", err
		}
		return checkFlatpak(id, run)
	})
}

func preparePI(home, id string, a artifact) (string, error) {
	name := id + "-" + a.Version + ".piplug"
	a.URL = "https://raw.githubusercontent.com/AIUO-Net/pi-desktop-plugins/main/packages/" + name
	dir := filepath.Join(home, "My Fedora", "PI Desktop")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if file, err := os.Open(path); err == nil {
		defer file.Close()
		if err := verifyCopy(io.Discard, file, a.SHA256); err != nil {
			return "", fmt.Errorf("файл уже существует и отличается: %s", path)
		}
	} else {
		tmp, err := os.MkdirTemp(dir, ".download-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmp)
		src := filepath.Join(tmp, name)
		if err := download(a, src); err != nil {
			return "", err
		}
		if err := os.Link(src, path); err != nil {
			return "", err
		}
	}
	return "Пакет проверен. Откройте в PI Desktop → Plugins → Install plugin package и подтвердите разрешения: " + path, nil
}

func installExtension(id string, run runner) (string, error) {
	return temporary(func(dir string) (string, error) {
		root, err := fs.Sub(assets, "data/extensions/"+id)
		if err != nil {
			return "", err
		}
		file := filepath.Join(dir, "extension.zip")
		f, err := os.Create(file)
		if err != nil {
			return "", err
		}
		z := zip.NewWriter(f)
		err = z.AddFS(root)
		zErr := z.Close()
		fErr := f.Close()
		if err != nil {
			return "", err
		}
		if zErr != nil {
			return "", zErr
		}
		if fErr != nil {
			return "", fErr
		}
		if _, err = run("gnome-extensions", "install", file); err != nil {
			return "", err
		}
		return "Установлено. После повторного входа включите расширение в GNOME", nil
	})
}

func installOpenCode(home string, a artifact) (string, error) {
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".opencode-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "opencode.tar.gz")
	if err := download(a, file); err != nil {
		return "", err
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if err != nil {
			return "", err
		}
		if header.Typeflag != tar.TypeReg || strings.TrimPrefix(header.Name, "./") != "opencode" {
			continue
		}
		path := filepath.Join(tmp, "opencode")
		b, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(b, tr)
		closeErr := b.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		target := filepath.Join(dir, "opencode")
		if err = os.Link(path, target); err != nil {
			return "", err
		}
		return "Установлено: " + target, nil
	}
}

func installPython(home string, run runner) (string, error) {
	raw, err := assets.ReadFile("data/python-requirements.txt")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".local", "share", "my-fedora", "python-tools")
	if _, err := os.Lstat(dir); err == nil {
		return "", fmt.Errorf("уже есть окружение %s, оно оставлено без изменений", dir)
	}
	if _, err := run("python3.14", "-m", "venv", dir); err != nil {
		return "", err
	}
	return temporary(func(tmp string) (string, error) {
		path := filepath.Join(tmp, "requirements.txt")
		if err := os.WriteFile(path, raw, 0600); err != nil {
			return "", err
		}
		_, err := run(filepath.Join(dir, "bin", "python"), "-m", "pip", "--isolated", "install", "--index-url", "https://pypi.org/simple", "--prefer-binary", "-r", path)
		if err != nil {
			return "", err
		}
		return "Установлено в " + dir, os.WriteFile(filepath.Join(dir, ".installed"), nil, 0600)
	})
}
