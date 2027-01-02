package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadRecovery(t *testing.T) {
	for _, mode := range []string{"resume", "replace", "bad-tag", "bad-range", "no-etag", "mismatch", "404", "429", "timeout", "existing"} {
		t.Run(mode, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "file")
			if mode == "existing" {
				if err := os.WriteFile(file, []byte("mine"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var calls int
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				body := "abcdef"
				code := 200
				h := http.Header{}
				h.Set("ETag", `"v1"`)
				size := int64(6)
				if calls == 1 {
					switch mode {
					case "404":
						code = 404
					case "429":
						code = 429
						h.Set("Retry-After", "3")
					case "timeout":
						return nil, context.DeadlineExceeded
					case "mismatch":
						body = "broken"
					case "no-etag":
						h.Del("ETag")
						body = "old"
					case "replace":
						body = "old"
					default:
						body = "abc"
					}
				} else if calls == 2 && (mode == "resume" || mode == "replace" || mode == "bad-tag" || mode == "bad-range") {
					if r.Header.Get("Range") != "bytes=3-" || r.Header.Get("If-Range") != `"v1"` {
						t.Fatalf("missing Range %v", r.Header)
					}
					if mode == "replace" {
						h.Set("ETag", `"v2"`)
					} else {
						code, body, size = 206, "def", 3
						h.Set("Content-Range", "bytes 3-5/6")
						if mode == "bad-tag" {
							h.Set("ETag", `"v2"`)
						}
						if mode == "bad-range" {
							h.Set("Content-Range", "bytes 2-4/6")
						}
					}
				} else if r.Header.Get("Range") != "" {
					t.Fatal("unexpected range")
				}
				return &http.Response{StatusCode: code, Header: h, ContentLength: size, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			wait := func(ctx context.Context, d time.Duration) error {
				if d < time.Second || (mode == "429" && d < 3*time.Second) {
					t.Fatal("short backoff", d)
				}
				return nil
			}
			err := downloadWith(context.Background(), client, artifact{URL: "https://example.test/a", SHA256: digest([]byte("abcdef"))}, file, wait)
			data, readErr := os.ReadFile(file)
			if currentTransfer().Stage != "" {
				t.Fatal("stale progress")
			}
			switch mode {
			case "404", "mismatch":
				if err == nil || !os.IsNotExist(readErr) || calls != 1 {
					t.Fatal(err, readErr, calls)
				}
			case "existing":
				if err == nil || string(data) != "mine" || calls != 0 {
					t.Fatal(err, calls)
				}
			default:
				want := 2
				if mode == "bad-tag" || mode == "bad-range" {
					want = 3
				}
				if err != nil || string(data) != "abcdef" || calls != want {
					t.Fatal(err, string(data), calls)
				}
			}
		})
	}
}
func TestDownloadInterruptedTLS(t *testing.T) {
	var calls int
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("ETag", `"known"`)
		if r.Header.Get("Range") == "bytes=3-" {
			w.Header().Set("Content-Range", "bytes 3-5/6")
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, "def")
			return
		}
		w.Header().Set("Content-Length", "6")
		io.WriteString(w, "abc")
	}))
	defer s.Close()
	err := downloadWith(context.Background(), s.Client(), artifact{URL: s.URL, SHA256: digest([]byte("abcdef"))}, filepath.Join(t.TempDir(), "verified"), func(context.Context, time.Duration) error { return nil })
	if err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
}
