// Package browserlogin lets the user log into Instagram in a real browser
// window and then reads the resulting cookies, so nobody has to copy them out
// of devtools by hand.
//
// It does not automate the login: the user types their own password, answers
// their own 2FA prompt. The browser is a throwaway Chromium-family instance
// with an empty profile, driven over --remote-debugging-pipe, so no TCP port
// is ever opened for other local processes to find. The profile is deleted
// when the window closes, and the cookies live on only inside the bridge.
package browserlogin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// LoginURL is where the browser is pointed.
const LoginURL = "https://www.instagram.com/accounts/login/"

// ErrNoBrowser means no Chromium-family browser could be found.
var ErrNoBrowser = errors.New("找不到 Chrome／Chromium／Edge／Brave")

// Options tunes Login. The zero value is what real use wants.
type Options struct {
	// Browser overrides the executable lookup.
	Browser string
	// Headless runs without a window; only meaningful for tests.
	Headless bool
	// ProfileDir keeps the browser profile between runs, so after the first
	// login the window opens already signed in and finishes by itself. Empty
	// means a throwaway profile that is deleted afterwards. The directory
	// holds the Instagram session, so it is created 0700.
	ProfileDir string
	// URL overrides LoginURL.
	URL string
	// Poll is how often cookies are checked (default 1s).
	Poll time.Duration
	// Settle is how long to keep collecting after the session cookie shows
	// up, so cookies set a moment later still make it in (default 2s).
	Settle time.Duration
	// Want reports whether the cookie jar is complete enough to stop
	// waiting. The default wants an instagram.com sessionid.
	Want func(jar map[string]string) bool
}

// Find returns the first Chromium-family browser it can locate.
func Find() (string, bool) {
	for _, c := range candidates() {
		if filepath.IsAbs(c) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c, true
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p, true
		}
	}
	return "", false
}

func candidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		return nil
	default:
		return []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge"}
	}
}

// Login opens the browser, waits for the user to finish logging in, and
// returns the instagram.com cookies. It returns when the cookies are there,
// the user closes the window, or ctx ends.
func Login(ctx context.Context, opts Options) (map[string]string, error) {
	bin := opts.Browser
	if bin == "" {
		var ok bool
		if bin, ok = Find(); !ok {
			return nil, ErrNoBrowser
		}
	}
	if opts.URL == "" {
		opts.URL = LoginURL
	}
	if opts.Poll == 0 {
		opts.Poll = time.Second
	}
	if opts.Settle == 0 {
		opts.Settle = 2 * time.Second
	}
	if opts.Want == nil {
		opts.Want = func(jar map[string]string) bool { return jar["sessionid"] != "" }
	}

	profile := opts.ProfileDir
	if profile == "" {
		var err error
		if profile, err = os.MkdirTemp("", "quietdm-login-"); err != nil {
			return nil, err
		}
		defer os.RemoveAll(profile)
	} else if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}

	childRead, toChild, err := os.Pipe() // parent writes, browser reads (fd 3)
	if err != nil {
		return nil, err
	}
	fromChild, childWrite, err := os.Pipe() // browser writes (fd 4), parent reads
	if err != nil {
		return nil, err
	}

	args := []string{
		"--remote-debugging-pipe",
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		"--password-store=basic",
		"--use-mock-keychain",
	}
	if opts.Headless {
		args = append(args, "--headless=new")
	}
	args = append(args, opts.URL)

	cmd := exec.Command(bin, args...)
	cmd.ExtraFiles = []*os.File{childRead, childWrite}
	if os.Getenv("QUIETDM_LOGIN_DEBUG") != "" {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start browser: %w", err)
	}
	// The child holds its own copies now.
	childRead.Close()
	childWrite.Close()

	c := newConn(toChild, fromChild)
	defer func() {
		_, _ = c.call(context.Background(), "Browser.close", nil, time.Second)
		c.close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}()

	tick := time.NewTicker(opts.Poll)
	defer tick.Stop()
	var found time.Time
	var jar map[string]string
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.closed:
			if jar != nil && opts.Want(jar) {
				return jar, nil
			}
			return nil, errors.New("瀏覽器視窗被關掉了，還沒登入完成")
		case <-tick.C:
		}
		got, err := instagramCookies(ctx, c)
		if err != nil {
			continue
		}
		jar = got
		if opts.Want(jar) {
			if found.IsZero() {
				found = time.Now()
			}
			if time.Since(found) >= opts.Settle {
				return jar, nil
			}
		}
	}
}

// instagramCookies reads every cookie the browser holds and keeps the
// instagram.com ones. Storage.getCookies is browser-wide and includes
// HttpOnly cookies, which page JavaScript cannot see.
func instagramCookies(ctx context.Context, c *conn) (map[string]string, error) {
	raw, err := c.call(ctx, "Storage.getCookies", nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var res struct {
		Cookies []struct {
			Name   string `json:"name"`
			Value  string `json:"value"`
			Domain string `json:"domain"`
		} `json:"cookies"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	jar := map[string]string{}
	for _, ck := range res.Cookies {
		d := strings.TrimPrefix(ck.Domain, ".")
		if (d == "instagram.com" || strings.HasSuffix(d, ".instagram.com")) && ck.Value != "" {
			jar[ck.Name] = ck.Value
		}
	}
	return jar, nil
}

// conn speaks the DevTools protocol over the pipe: JSON messages, each
// terminated by a NUL byte.
type conn struct {
	w      io.WriteCloser
	r      io.Closer
	mu     sync.Mutex
	seq    int
	wait   map[int]chan response
	closed chan struct{}
}

type response struct {
	Result json.RawMessage
	Err    *struct {
		Message string `json:"message"`
	}
}

func newConn(w io.WriteCloser, r io.ReadCloser) *conn {
	c := &conn{w: w, r: r, wait: map[int]chan response{}, closed: make(chan struct{})}
	go c.readLoop(r)
	return c
}

func (c *conn) readLoop(r io.Reader) {
	defer close(c.closed)
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		msg, err := br.ReadBytes(0)
		if len(msg) > 0 {
			c.dispatch(bytes.TrimRight(msg, "\x00"))
		}
		if err != nil {
			return
		}
	}
}

func (c *conn) dispatch(msg []byte) {
	var m struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(msg, &m) != nil || m.ID == 0 {
		return // an event; nothing here listens for any
	}
	c.mu.Lock()
	ch := c.wait[m.ID]
	delete(c.wait, m.ID)
	c.mu.Unlock()
	if ch != nil {
		ch <- response{Result: m.Result, Err: m.Error}
	}
}

func (c *conn) call(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.seq++
	id := c.seq
	ch := make(chan response, 1)
	c.wait[id] = ch
	c.mu.Unlock()

	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, _ := json.Marshal(req)
	if _, err := c.w.Write(append(b, 0)); err != nil {
		return nil, err
	}
	select {
	case resp := <-ch:
		if resp.Err != nil {
			return nil, errors.New(resp.Err.Message)
		}
		return resp.Result, nil
	case <-time.After(timeout):
		return nil, errors.New("browser did not answer")
	case <-c.closed:
		return nil, errors.New("browser closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *conn) close() {
	c.w.Close()
	c.r.Close()
}
