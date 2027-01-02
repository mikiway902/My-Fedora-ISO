package main

import (
	"bytes"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppArtCatalog(t *testing.T) {
	const id = "org.example.App"
	const url = "https://dl.flathub.org/media/org/example/App/abc/screenshots/photo.png"
	for _, v := range []string{url, strings.Replace(url, "https:", "http:", 1), strings.Replace(url, "org/", "other/", 1), url + "?redirect", url + "#anchor", strings.Replace(url, "abc/", "../", 1), strings.Replace(url, "abc/", "%2e%2e/", 1), strings.Replace(url, "dl.", "attacker@dl.", 1), strings.Replace(url, ".org/", ".org.attacker/", 1)} {
		if artURL(id, v) != (v == url) {
			t.Fatal(v)
		}
	}
	f := filepath.Join(t.TempDir(), "appstream.xml")
	inventoryFile(t, f, `<component>
<id>org.example.App</id>
<image width="300">`+url+`.small</image>
<image width="751">https://example.org/other</image>
<image width="960">`+url+`</image>
</component>
<component>
<id>org.example.App2</id>
<image width="900">`+url+`</image>
</component>`)
	if screenshotURL(f, id) != url || screenshotURL(f, id+"2") != "" {
		t.Fatal("wrong screenshot")
	}
}
func TestAppArtCache(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("LOCALAPPDATA", root)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	const id = "org.example.App"
	icon := filepath.Join(root, "icons/64x64", id+".png")
	inventoryFile(t, icon, data.String())
	src := iconFromDisk(id, []string{root})
	if !strings.HasPrefix(src, "data:image/png;base64,") || savedImage(icon, 2) != "" || imageData([]byte("<svg/>")) != "" {
		t.Fatal("image validation")
	}
	request := httptest.NewRequest("POST", "http://localhost", nil)
	cache, err := os.UserCacheDir()
	if err != nil || cache != root {
		t.Skip("requires isolated cache")
	}
	folder := filepath.Join(cache, "my-fedora", "screenshots")
	path := filepath.Join(folder, digest([]byte(id)))
	cacheShot(folder, path, data.Bytes())
	for _, age := range []time.Duration{0, 8 * 24 * time.Hour} {
		tm := time.Now().Add(-age)
		if err = os.Chtimes(path, tm, tm); err != nil {
			t.Fatal(err)
		}
		if got, e := shotFromCatalog(request, nil, id); e != nil || got != src {
			t.Fatal(e)
		}
	}
	inventoryFile(t, filepath.Join(folder, "unrelated"), "keep")
	for n := range 30 {
		cacheShot(folder, filepath.Join(folder, digest([]byte{byte(n)})), data.Bytes())
	}
	files, err := os.ReadDir(folder)
	if err != nil || len(files) != 25 || smallText(filepath.Join(folder, "unrelated")) != "keep" {
		t.Fatal(files, err)
	}
}
