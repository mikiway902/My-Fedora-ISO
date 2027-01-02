package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Only one installer owns a transfer at a time (session.busy). Expose counters,
// never file paths or signed redirect URLs, to the private window.
type transferStatus struct {
	Received int64  `json:"received"`
	Total    int64  `json:"total"`
	Rate     int64  `json:"rate"`
	Attempt  int    `json:"attempt"`
	Stage    string `json:"stage"`
}

var transfer struct {
	sync.Mutex
	value transferStatus
}

func setTransfer(st transferStatus) {
	transfer.Lock()
	transfer.value = st
	transfer.Unlock()
}
func currentTransfer() transferStatus {
	transfer.Lock()
	defer transfer.Unlock()
	return transfer.value
}

type downloadMeter struct {
	*os.File
	state transferStatus
	since time.Time
	start int64
}

func (m *downloadMeter) Write(b []byte) (int, error) {
	n, err := m.File.Write(b)
	m.state.Received += int64(n)
	if elapsed := time.Since(m.since); elapsed >= 250*time.Millisecond {
		m.state.Rate = int64(float64(m.state.Received-m.start) / elapsed.Seconds())
		setTransfer(m.state)
		m.start, m.since = m.state.Received, time.Now()
	}
	return n, err
}

func temporaryStatus(n int) bool {
	return n == 408 || n == 429 || n == 500 || n == 502 || n == 503 || n == 504
}
func temporaryFailure(err error) bool {
	var network net.Error
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.As(err, &network) && (network.Timeout() || network.Temporary()) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED)
}
func retryDelay(h http.Header, attempt int) time.Duration {
	d := time.Second << (attempt - 1)
	if value := h.Get("Retry-After"); value != "" {
		if n, err := strconv.ParseUint(value, 10, 31); err == nil {
			d = max(d, time.Duration(n)*time.Second)
		} else if until, err := http.ParseTime(value); err == nil {
			d = max(d, time.Until(until))
		}
	}
	return d
}
func delay(ctx context.Context, d time.Duration) error {
	if d > time.Minute {
		return fmt.Errorf("источник просит повторить загрузку позже")
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var byteRange = regexp.MustCompile(`^bytes ([0-9]+)-([0-9]+)/([0-9]+)$`)

func resumedBody(res *http.Response, pos, total int64, tag string) bool {
	v := byteRange.FindStringSubmatch(res.Header.Get("Content-Range"))
	if v == nil || pos <= 0 || pos >= total || tag == "" || res.Header.Get("ETag") != tag {
		return false
	}
	start, e1 := strconv.ParseInt(v[1], 10, 64)
	end, e2 := strconv.ParseInt(v[2], 10, 64)
	size, e3 := strconv.ParseInt(v[3], 10, 64)
	return e1 == nil && e2 == nil && e3 == nil && start == pos && end == total-1 && size == total && (res.ContentLength < 0 || res.ContentLength == total-pos)
}

func download(a artifact, dest string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	client := &http.Client{CheckRedirect: secureRedirect, Timeout: 6 * time.Minute}
	return downloadWith(ctx, client, a, dest, delay)
}

// A partial download never survives the operation. Only append with the same
// strong validator and an exact range. A server may send the full file instead.
// In every case hash the complete file from byte zero before returning it.
func downloadWith(ctx context.Context, client *http.Client, a artifact, dest string, wait func(context.Context, time.Duration) error) error {
	if _, err := hex.DecodeString(a.SHA256); err != nil || len(a.SHA256) != 64 || !strings.HasPrefix(a.URL, "https://") {
		return fmt.Errorf("нет проверенного источника")
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	verified := false
	defer func() {
		if !verified {
			f.Close()
			os.Remove(dest)
		}
		setTransfer(transferStatus{})
	}()
	const maxSize int64 = 8 << 30
	var tag string
	var pos, total int64
	var pause time.Duration
	for attempt := 1; attempt <= 4; attempt++ {
		st := transferStatus{Attempt: attempt, Received: pos, Total: total, Stage: "Подключение"}
		if attempt > 1 {
			st.Stage = "Повторная загрузка"
			setTransfer(st)
			if err = wait(ctx, pause); err != nil {
				return err
			}
		}
		setTransfer(st)
		req, err := http.NewRequestWithContext(ctx, "GET", a.URL, nil)
		if err != nil {
			return fmt.Errorf("неверный адрес источника")
		}
		req.Header.Set("Accept-Encoding", "identity")
		if pos > 0 && pos < total && tag != "" {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", pos))
			req.Header.Set("If-Range", tag)
		}
		res, err := client.Do(req)
		pause = retryDelay(nil, attempt)
		if err != nil {
			if temporaryFailure(err) && ctx.Err() == nil {
				continue
			}
			return fmt.Errorf("не удалось подключиться к источнику загрузки")
		}
		switch res.StatusCode {
		case http.StatusOK:
			if err = f.Truncate(0); err == nil {
				_, err = f.Seek(0, io.SeekStart)
			}
			if err != nil {
				res.Body.Close()
				return err
			}
			pos, total, tag = 0, res.ContentLength, res.Header.Get("ETag")
			if len(tag) < 2 || !strings.HasPrefix(tag, `"`) || !strings.HasSuffix(tag, `"`) {
				tag = ""
			}
		case http.StatusPartialContent:
			if req.Header.Get("Range") == "" || !resumedBody(res, pos, total, tag) {
				res.Body.Close()
				if req.Header.Get("Range") == "" {
					return fmt.Errorf("источник вернул неполный файл")
				}
				pos, total, tag = 0, 0, ""
				continue
			}
		default:
			res.Body.Close()
			if res.StatusCode == 416 && pos > 0 {
				pos, total, tag = 0, 0, ""
				continue
			}
			if temporaryStatus(res.StatusCode) {
				pause = retryDelay(res.Header, attempt)
				continue
			}
			return fmt.Errorf("ошибка загрузки · HTTP %d", res.StatusCode)
		}
		if total > maxSize {
			res.Body.Close()
			return fmt.Errorf("размер файла превышает 8 ГиБ")
		}
		st.Stage, st.Received, st.Total = "Загрузка", pos, total
		setTransfer(st)
		meter := &downloadMeter{File: f, state: st, since: time.Now(), start: pos}
		// Hide os.File.ReadFrom so progress is reported even on fast paths.
		n, copyErr := io.Copy(struct{ io.Writer }{meter}, io.LimitReader(res.Body, maxSize-pos+1))
		res.Body.Close()
		pos += n
		if pos > maxSize {
			return fmt.Errorf("размер файла превышает 8 ГиБ")
		}
		if copyErr != nil {
			if temporaryFailure(copyErr) && ctx.Err() == nil {
				continue
			}
			return fmt.Errorf("не удалось сохранить загрузку · %w", copyErr)
		}
		if total >= 0 && pos != total {
			continue
		}
		setTransfer(transferStatus{Stage: "Проверка SHA256", Attempt: attempt, Received: pos, Total: pos})
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err = verifyCopy(io.Discard, f, a.SHA256); err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		verified = true
		return nil
	}
	return fmt.Errorf("загрузка прервана после четырёх попыток. Проверьте подключение и повторите установку")
}
