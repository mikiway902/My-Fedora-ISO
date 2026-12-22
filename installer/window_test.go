package main

import (
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// Exercise the real transport without needing a display on the build host.
func TestWindowOwnsSession(t *testing.T) {
	for _, name := range []string{"close", "startup error"} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			s := &session{host: l.Addr().String(), path: "/test/", html: []byte("My Fedora")}
			var want error
			if name == "startup error" {
				want = errors.New("no WebKit")
			}
			err = serveWindow(l, s, func(address string, current *session) error {
				if address != "http://"+s.host+s.path || current != s {
					t.Fatal("wrong session")
				}
				if want != nil {
					return want
				}
				client := http.Client{Timeout: 3 * time.Second}
				response, err := client.Get(address)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				data, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != 200 || string(data) != "My Fedora" {
					t.Fatal(response.StatusCode, err)
				}
				return nil
			})
			if err != want {
				t.Fatal(err)
			}
			if conn, err := net.DialTimeout("tcp4", s.host, time.Second); err == nil {
				conn.Close()
				t.Fatal("listener survived window close")
			}
		})
	}
}
