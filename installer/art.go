package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Icons are read from Flatpak's own cache. Screenshots require an explicit
// click. Only HTTPS media URLs for the exact ID in that catalog are accepted.
func (t target) artRoots() []string {
	if t.platform != "linux" || t.linuxArch() == "" {
		return nil
	}
	var roots []string
	for _, root := range []string{filepath.Join(t.dataHome(), "flatpak"), "/var/lib/flatpak"} {
		if filepath.IsAbs(root) {
			roots = append(roots, filepath.Join(root, "appstream/flathub", t.linuxArch(), "active"))
		}
	}
	return roots
}
func artURL(id, raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Host == "dl.flathub.org" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && !strings.Contains(u.Path, "..") && !strings.ContainsAny(u.Path, "\\\r\n") && u.RawPath == "" && strings.HasPrefix(u.Path, "/media/"+strings.ReplaceAll(id, ".", "/")+"/") && strings.Contains(u.Path, "/screenshots/")
}
func screenshotURL(path, id string) string {
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, 100<<20))
	scanner.Buffer(nil, 512<<10)
	found := false
	fallback := ""
	for scanner.Scan() {
		b := bytes.TrimSpace(scanner.Bytes())
		if !found {
			found = bytes.Equal(b, []byte("<id>"+id+"</id>"))
			continue
		}
		if bytes.HasPrefix(b, []byte("</component>")) {
			break
		}
		if !bytes.HasPrefix(b, []byte("<image ")) {
			continue
		}
		var im struct {
			Width int    `xml:"width,attr"`
			URL   string `xml:",chardata"`
		}
		if xml.Unmarshal(b, &im) != nil || !artURL(id, im.URL) {
			continue
		}
		if im.Width >= 620 && im.Width <= 1300 {
			return im.URL
		}
		if fallback == "" && im.Width <= 2400 {
			fallback = im.URL
		}
	}
	return fallback
}
func imageData(b []byte) string {
	meta, kind, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || meta.Width < 1 || meta.Height < 1 || meta.Width > 4096 || meta.Height > 4096 || kind != "png" && kind != "jpeg" {
		return ""
	}
	return "data:image/" + kind + ";base64," + base64.StdEncoding.EncodeToString(b)
}
func savedImage(file string, limit int64) string {
	stat, e := os.Lstat(file)
	if e != nil || !stat.Mode().IsRegular() || stat.Size() > limit {
		return ""
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	return imageData(b)
}
func iconFromDisk(id string, roots []string) string {
	for _, root := range roots {
		icon := savedImage(filepath.Join(root, "icons/64x64", id+".png"), 256<<10)
		if icon != "" {
			return icon
		}
	}
	return ""
}
func cacheShot(dir, path string, b []byte) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return
	}
	entries, _ := os.ReadDir(dir)
	var files []os.FileInfo
	for _, e := range entries {
		if !backupID.MatchString(e.Name()) || e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, info)
		}
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for len(files) >= 24 {
		_ = os.Remove(filepath.Join(dir, files[0].Name()))
		files = files[1:]
	}
	_ = writeAtomic(path, b, 0600)
}
func shotFromCatalog(r *http.Request, roots []string, id string) (string, error) {
	const limit = 3 << 20
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "my-fedora", "screenshots")
	path := filepath.Join(dir, digest([]byte(id)))
	cached := savedImage(path, limit)
	if cached != "" {
		if st, e := os.Stat(path); e == nil && time.Since(st.ModTime()) < 7*24*time.Hour {
			return cached, nil
		}
	}
	for _, root := range roots {
		address := screenshotURL(filepath.Join(root, "appstream.xml"), id)
		if address == "" {
			continue
		}
		req, e := http.NewRequestWithContext(r.Context(), http.MethodGet, address, nil)
		if e != nil {
			continue
		}
		client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, e := client.Do(req)
		if e != nil {
			continue
		}
		raw, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
		res.Body.Close()
		if e != nil || len(raw) > limit || res.StatusCode != 200 {
			continue
		}
		if src := imageData(raw); src != "" {
			cacheShot(dir, path, raw)
			return src, nil
		}
	}
	if cached != "" {
		return cached, nil
	}
	return "", fmt.Errorf("снимок недоступен. Проверьте сеть и локальный каталог Flathub")
}
func (s *session) artAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID   string
		Shot bool
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || len(in.ID) > 200 || !packageID.MatchString(in.ID) {
		http.Error(w, "invalid", 400)
		return
	}
	roots := host(s.run).artRoots()
	resp := map[string]string{}
	if in.Shot {
		if !s.art.TryLock() {
			http.Error(w, "busy", 409)
			return
		}
		defer s.art.Unlock()
		src, e := shotFromCatalog(r, roots, in.ID)
		if e != nil {
			resp["error"] = e.Error()
		} else {
			resp["image"] = src
		}
	} else {
		resp["image"] = iconFromDisk(in.ID, roots)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
