package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Release builds set this from a validated my-fedora-vMAJOR.MINOR.PATCH tag.
var appVersion = "0.1.1"

const (
	appRepo       = "mikiway902/My-Fedora-ISO"
	appTags       = "my-fedora-v"
	appAPI        = "https://api.github.com/repos/" + appRepo + "/releases?per_page=100"
	appDownloads  = "https://github.com/" + appRepo + "/releases/download/"
	checksums     = "SHA256SUMS"
	proof         = checksums + ".sigstore.json"
	maxExecutable = 64 << 20
)

var stableVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func binaryName(platform, arch string) string {
	if (platform != "linux" && platform != "windows") || (arch != "amd64" && arch != "arm64") {
		return ""
	}
	name := "my-fedora-" + platform + "-" + arch
	if platform == "windows" {
		name += ".exe"
	}
	return name
}

func latestApp(rows []githubRelease, current, name string) (string, error) {
	if name == "" || !stableVersion.MatchString(current) {
		return "", fmt.Errorf("неизвестная версия или платформа My Fedora")
	}
	best := current
	var release githubRelease
	for _, row := range rows {
		v, app := strings.CutPrefix(row.Tag, appTags)
		if app && !row.Draft && !row.Prerelease && stableVersion.MatchString(v) && newerRelease(v, best) {
			best, release = v, row
		}
	}
	if best == current {
		return "", nil
	}
	// Never use a URL supplied by a release, even after matching the name.
	for _, want := range []string{name, checksums, proof} {
		found := false
		for _, a := range release.Assets {
			if a.Name == want {
				if found || a.URL != appDownloads+release.Tag+"/"+want || a.State != "uploaded" {
					return "", fmt.Errorf("не удалось подтвердить файл %s", want)
				}
				found = true
			}
		}
		if !found {
			return "", fmt.Errorf("в выпуске %s нет файла %s", best, want)
		}
	}
	return best, nil
}

// Only the pinned project key is authoritative. No key or certificate from
// GitHub, the downloaded bundle, a profile or the user's settings is trusted.
type signedUpdate struct {
	Version      string
	Sums, Bundle []byte
}

func (u signedUpdate) expected(public []byte, current, name string) (string, error) {
	if name == "" || !stableVersion.MatchString(u.Version) || !newerRelease(u.Version, current) {
		return "", fmt.Errorf("версия обновления My Fedora не подходит")
	}
	block, _ := pem.Decode(public)
	if block == nil {
		return "", fmt.Errorf("нет ключа обновлений My Fedora")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	pub, ok := key.(*ecdsa.PublicKey)
	if err != nil || !ok {
		return "", fmt.Errorf("неверный ключ обновлений My Fedora")
	}
	var b struct {
		MediaType        string
		MessageSignature struct {
			MessageDigest struct {
				Algorithm string
				Digest    []byte
			}
			Signature []byte
		}
	}
	sum := sha256.Sum256(u.Sums)
	if json.Unmarshal(u.Bundle, &b) != nil || b.MediaType != "application/vnd.dev.sigstore.bundle.v0.3+json" ||
		b.MessageSignature.MessageDigest.Algorithm != "SHA2_256" ||
		!bytes.Equal(sum[:], b.MessageSignature.MessageDigest.Digest) ||
		!ecdsa.VerifyASN1(pub, sum[:], b.MessageSignature.Signature) {
		return "", fmt.Errorf("неверная подпись выпуска My Fedora")
	}
	lines := strings.Split(string(u.Sums), "\n")
	if lines[0] != "# "+appTags+u.Version {
		return "", fmt.Errorf("подпись относится к другой версии My Fedora")
	}
	hash := ""
	for _, line := range lines[1:] {
		value, file, ok := strings.Cut(line, "  ")
		if !ok || file != name {
			continue
		}
		if _, err := hex.DecodeString(value); hash != "" || len(value) != 64 || err != nil {
			return "", fmt.Errorf("некорректная сумма для %s", name)
		}
		hash = value
	}
	if hash == "" {
		return "", fmt.Errorf("нет подписанной суммы для %s", name)
	}
	return hash, nil
}

func verifyApp(data []byte, expected string) error {
	if len(data) == 0 || len(data) > maxExecutable || digest(data) != expected {
		return fmt.Errorf("SHA256 обновления My Fedora не совпадает")
	}
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil || info.Path != "my-fedora/installer" {
		return fmt.Errorf("файл не является сборкой My Fedora")
	}
	config := map[string]string{}
	for _, s := range info.Settings {
		config[s.Key] = s.Value
	}
	if config["GOOS"] != runtime.GOOS || config["GOARCH"] != runtime.GOARCH {
		return fmt.Errorf("обновление My Fedora для другой ОС или архитектуры")
	}
	return nil
}

type releaseFetch func(context.Context, string, int64) ([]byte, error)

func fetchApp(ctx context.Context, url string, limit int64) ([]byte, error) {
	client := http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		switch req.URL.Host {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			if req.URL.User == nil {
				return secureRedirect(req, via)
			}
		}
		return fmt.Errorf("неожиданное перенаправление GitHub")
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "My-Fedora/"+appVersion)
	resp, err := client.Do(req)
	if err != nil {
		// Redirect URLs may contain a short-lived credential.
		return nil, fmt.Errorf("не удалось подключиться к GitHub")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub · %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("не удалось прочитать файл обновления")
	}
	return data, nil
}

func downloadApp(ctx context.Context, fetch releaseFetch, pub []byte, rejected string) (signedUpdate, []byte, error) {
	var u signedUpdate
	name := binaryName(runtime.GOOS, runtime.GOARCH)
	data, err := fetch(ctx, appAPI, 8<<20)
	if err != nil {
		return u, nil, err
	}
	var releases []githubRelease
	if json.Unmarshal(data, &releases) != nil {
		return u, nil, fmt.Errorf("не удалось разобрать список выпусков GitHub")
	}
	u.Version, err = latestApp(releases, appVersion, name)
	if err != nil || u.Version == "" {
		return u, nil, err
	}
	if u.Version == rejected {
		return u, nil, fmt.Errorf("автоустановка версии %s приостановлена после отката", u.Version)
	}
	base := appDownloads + appTags + u.Version + "/"
	if u.Sums, err = fetch(ctx, base+checksums, 16<<10); err != nil {
		return u, nil, err
	}
	if u.Bundle, err = fetch(ctx, base+proof, 256<<10); err != nil {
		return u, nil, err
	}
	hash, err := u.expected(pub, appVersion, name)
	if err != nil {
		return u, nil, err
	}
	binary, err := fetch(ctx, base+name, maxExecutable)
	if err == nil {
		err = verifyApp(binary, hash)
	}
	return u, binary, err
}
