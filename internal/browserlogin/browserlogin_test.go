package browserlogin

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// A fake DevTools endpoint on two in-process pipes, to check the NUL framing
// and the request/response pairing without a browser.
func TestConnFramingAndPairing(t *testing.T) {
	reqR, reqW := io.Pipe()   // conn writes requests here
	respR, respW := io.Pipe() // fake browser writes responses here
	c := newConn(reqW, respR)
	defer c.close()

	go func() {
		buf := make([]byte, 4096)
		n, _ := reqR.Read(buf)
		if !strings.HasSuffix(string(buf[:n]), "\x00") || !strings.Contains(string(buf[:n]), `"Storage.getCookies"`) {
			t.Errorf("bad request %q", buf[:n])
		}
		// An unrelated event first, then the answer.
		respW.Write([]byte(`{"method":"Target.targetCreated","params":{}}` + "\x00"))
		respW.Write([]byte(`{"id":1,"result":{"cookies":[` +
			`{"name":"sessionid","value":"S","domain":".instagram.com"},` +
			`{"name":"c_user","value":"X","domain":".facebook.com"},` +
			`{"name":"csrftoken","value":"C","domain":"www.instagram.com"}]}}` + "\x00"))
	}()

	jar, err := instagramCookies(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if len(jar) != 2 || jar["sessionid"] != "S" || jar["csrftoken"] != "C" || jar["c_user"] != "" {
		t.Fatalf("got %v", jar)
	}
}

// With a real Chromium available, drive it headless to a blank page and check
// the whole pipe works and the profile is cleaned up. Skipped elsewhere.
func TestLoginWithRealBrowserHeadless(t *testing.T) {
	bin, ok := Find()
	if !ok {
		t.Skip("no Chromium-family browser installed")
	}
	before, _ := os.ReadDir(os.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// A Want that accepts anything makes Login return as soon as the first
	// Storage.getCookies round trip works, which proves the pipe end to end.
	jar, err := Login(ctx, Options{
		Browser: bin, Headless: true, URL: "about:blank",
		Poll: 100 * time.Millisecond, Settle: time.Nanosecond,
		Want: func(map[string]string) bool { return true },
	})
	if err != nil {
		t.Fatalf("login round trip: %v", err)
	}
	if len(jar) != 0 {
		t.Errorf("a fresh profile should hold no instagram cookies, got %v", jar)
	}
	after, _ := os.ReadDir(os.TempDir())
	if countProfiles(after) > countProfiles(before) {
		t.Error("temporary profile was left behind")
	}
}

func countProfiles(es []os.DirEntry) int {
	n := 0
	for _, e := range es {
		if strings.HasPrefix(e.Name(), "quietdm-login-") {
			n++
		}
	}
	return n
}

// A configured profile directory must survive the run (that is what keeps the
// user signed in) and must not be world-readable.
func TestProfileDirIsKept(t *testing.T) {
	bin, ok := Find()
	if !ok {
		t.Skip("no Chromium-family browser installed")
	}
	dir := t.TempDir() + "/profile"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := Login(ctx, Options{
		Browser: bin, Headless: true, URL: "about:blank", ProfileDir: dir,
		Poll: 100 * time.Millisecond, Settle: time.Nanosecond,
		Want: func(map[string]string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("profile dir was removed: %v", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		t.Errorf("profile dir is accessible to others: %v", st.Mode().Perm())
	}
}
