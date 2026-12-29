package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func appRow(t *testing.T, version, name string) githubRelease {
	t.Helper()
	var row githubRelease
	row.Tag = appTags + version
	for _, asset := range []string{name, checksums, proof} {
		row.Assets = append(row.Assets, struct {
			Name, Digest, State string
			URL                 string `json:"browser_download_url"`
		}{Name: asset, State: "uploaded", URL: appDownloads + row.Tag + "/" + asset})
	}
	return row
}

func TestAppReleaseSelection(t *testing.T) {
	for _, name := range []string{"my-fedora-linux-amd64", "my-fedora-linux-arm64", "my-fedora-windows-amd64.exe", "my-fedora-windows-arm64.exe"} {
		row := appRow(t, "1.10.0", name)
		rows := []githubRelease{{Tag: "desktop-f45-1"}, {Tag: "server-ai-f45-1"}, {Tag: "v90.0.0"},
			{Tag: appTags + "2.0.0", Draft: true}, {Tag: appTags + "3.0.0", Prerelease: true},
			{Tag: appTags + "2.0.0-rc.1"}, {Tag: appTags + "09.1.0"}, row, appRow(t, "1.9.9", name)}
		if v, err := latestApp(rows, "1.9.8", name); err != nil || v != "1.10.0" {
			t.Fatal(v, err)
		}
		if v, err := latestApp(rows, "1.10.0", name); err != nil || v != "" {
			t.Fatal("downgrade", v, err)
		}
		if _, err := latestApp(rows, "1.0.0", "other"); err == nil {
			t.Fatal("wrong platform accepted")
		}
		for _, i := range []int{0, 1, 2} {
			modified := appRow(t, "1.10.0", name)
			modified.Assets[i].URL = "https://example.org/other"
			if _, err := latestApp([]githubRelease{modified}, "1.0.0", name); err == nil {
				t.Fatal("foreign asset", i)
			}
			modified.Assets = append(modified.Assets[:i], modified.Assets[i+1:]...)
			if _, err := latestApp([]githubRelease{modified}, "1.0.0", name); err == nil {
				t.Fatal("missing asset", i)
			}
		}
	}
	if binaryName("windows", "arm64") != "my-fedora-windows-arm64.exe" || binaryName("linux", "amd64") != "my-fedora-linux-amd64" || binaryName("linux", "386") != "" {
		t.Fatal("platform mapping")
	}
}

func signedFixture(t *testing.T, version, sums string) (signedUpdate, []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(sums))
	sig, err := ecdsa.SignASN1(rand.Reader, priv, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := json.Marshal(map[string]any{
		"mediaType":        "application/vnd.dev.sigstore.bundle.v0.3+json",
		"messageSignature": map[string]any{"messageDigest": map[string]any{"algorithm": "SHA2_256", "digest": sum[:]}, "signature": sig},
	})
	if err != nil {
		t.Fatal(err)
	}
	return signedUpdate{version, []byte(sums), bundle}, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func TestSignedVersionAndPlatform(t *testing.T) {
	name := binaryName(runtime.GOOS, runtime.GOARCH)
	hash := digest([]byte("test"))
	line := hash + "  " + name + "\n"
	sums := "# my-fedora-v1.2.3\n" + line
	u, key := signedFixture(t, "1.2.3", sums)
	if got, err := u.expected(key, "1.2.2", name); err != nil || got != hash {
		t.Fatal(got, err)
	}
	if _, err := u.expected(key, "1.2.3", name); err == nil {
		t.Fatal("replay")
	}
	if _, err := u.expected(key, "1.2.2", "another-platform"); err == nil {
		t.Fatal("platform")
	}
	other, foreign := signedFixture(t, "1.2.3", sums+line)
	if _, err := u.expected(foreign, "1.2.2", name); err == nil {
		t.Fatal("wrong key")
	}
	if _, err := other.expected(foreign, "1.2.2", name); err == nil {
		t.Fatal("duplicate")
	}
	relabeled := u
	relabeled.Version = "1.2.4"
	if _, err := relabeled.expected(key, "1.2.2", name); err == nil {
		t.Fatal("relabeled")
	}
	u.Sums = append(u.Sums, ' ')
	if _, err := u.expected(key, "1.2.2", name); err == nil {
		t.Fatal("manifest modified")
	}
	if verifyApp([]byte("test"), hash) == nil || verifyApp([]byte("wrong"), hash) == nil {
		t.Fatal("not an application")
	}
}

func TestRejectedUpdateStopsBeforeDownload(t *testing.T) {
	name := binaryName(runtime.GOOS, runtime.GOARCH)
	row := appRow(t, "9.0.0", name)
	rows, _ := json.Marshal([]githubRelease{row})
	for _, blocked := range []string{"9.0.0", ""} {
		calls := 0
		_, _, err := downloadApp(context.Background(), func(ctx context.Context, url string, limit int64) ([]byte, error) {
			calls++
			switch url {
			case appAPI:
				return rows, nil
			case appDownloads + row.Tag + "/" + checksums, appDownloads + row.Tag + "/" + proof:
				return []byte("invalid"), nil
			default:
				t.Fatalf("downloaded unverified executable %s", url)
			}
			return nil, nil
		}, updateKey(), blocked)
		if err == nil || (blocked != "" && calls != 1) || (blocked == "" && calls != 3) {
			t.Fatal(err, calls)
		}
	}
}

func TestRetryAfterRejectedUpdate(t *testing.T) {
	const version = "1.2.3"
	d := desktop{exe: filepath.Join(t.TempDir(), "my-fedora"), self: selfStatus{Rejected: version}}
	if err := os.WriteFile(d.exe, []byte("previous"), 0755); err != nil {
		t.Fatal(err)
	}
	// The staging operation follows a verified download. Simulate a later
	// change of trust by signing with a different key from the embedded one.
	name := binaryName(runtime.GOOS, runtime.GOARCH)
	data := []byte("candidate")
	u, _ := signedFixture(t, version, "# "+appTags+version+"\n"+digest(data)+"  "+name+"\n")
	if err := d.stageUpdate(u, data); err != nil {
		t.Fatal(err)
	}
	if d.self.Pending != version || d.self.Rejected != "" {
		t.Fatal(d.self)
	}
	if _, err := d.prepared(); err == nil {
		t.Fatal("staged signature was not rechecked")
	}
	if got, err := os.ReadFile(d.exe); err != nil || string(got) != "previous" {
		t.Fatal(string(got), err)
	}
}

func TestSelfSchedule(t *testing.T) {
	now := time.Now()
	d := desktop{prefs: preferences{Self: true, Hours: 12}, installed: true, current: true}
	if !d.selfDue(now) || d.due(now) {
		t.Fatal("schedules coupled")
	}
	d.self.Checked = now.Unix()
	if d.selfDue(now.Add(time.Hour)) || !d.selfDue(now.Add(6*time.Hour)) {
		t.Fatal("interval")
	}
	d.self.Error = "offline"
	if !d.selfDue(now.Add(time.Hour)) {
		t.Fatal("retry")
	}
	d.self.Pending = "1.0.0"
	if d.selfDue(now.Add(24 * time.Hour)) {
		t.Fatal("repeated download")
	}
	d.self = selfStatus{}
	d.installed = false
	if d.selfDue(now) || d.checkSelf(true) == nil {
		t.Fatal("portable")
	}
	d.installed = true
	d.prefs.Self = false
	if d.selfDue(now) {
		t.Fatal("disabled")
	}
}

func TestRestartWaitsForPackageOperations(t *testing.T) {
	called := false
	d := &desktop{dir: t.TempDir(), installed: true, current: true, self: selfStatus{Pending: "1.0.0"}, dispatch: func(action windowAction) { called = action == quitApp }}
	s := session{desktop: d}
	post := func(action string) string {
		w := httptest.NewRecorder()
		s.desktopAPI(w, httptest.NewRequest("POST", "/", strings.NewReader("{}")), action)
		return w.Body.String()
	}
	s.busy.Lock()
	if got := post("desktop-self-restart"); called || !strings.Contains(got, "error") {
		t.Fatal(got)
	}
	s.busy.Unlock()
	s.saving.Store(true)
	if got := post("desktop-self-restart"); called || !strings.Contains(got, "error") {
		t.Fatal(got)
	}
	s.saving.Store(false)
	d.startupID = fmt.Sprintf("%032d", 1)
	file := filepath.Join(d.dir, "ready-"+d.startupID)
	if !strings.Contains(post("updates-status"), `"awaitingReady":true`) {
		t.Fatal("missing UI readiness request")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("reading status was enough to acknowledge startup")
	}
	post("desktop-ready")
	if data, err := os.ReadFile(file); err != nil || string(data) != appVersion || d.startupID != "" {
		t.Fatal(string(data), err)
	}
	post("desktop-self-restart")
	if !called || !d.restarting || s.busy.TryLock() {
		t.Fatal("unprotected restart")
	}
}
