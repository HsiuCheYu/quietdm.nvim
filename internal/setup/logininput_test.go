package setup

import (
	"bufio"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
)

func decode(t *testing.T, s string) map[string]string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("not JSON: %q: %v", s, err)
	}
	return m
}

func TestNormalizeCurlMultiline(t *testing.T) {
	in := "curl --url 'https://www.instagram.com/' \\\n" +
		"  -H 'accept: text/html' \\\n" +
		"  -b 'sessionid=AAA%3Ab; csrftoken=CCC; wd=1x2; ig_lang=; mid=M' \\\n" +
		"  -H 'user-agent: x'"
	got, names := normalizeLoginInput(in)
	want := map[string]string{"sessionid": "AAA%3Ab", "csrftoken": "CCC", "mid": "M"}
	if !reflect.DeepEqual(decode(t, got), want) {
		t.Fatalf("got %s", got)
	}
	if !reflect.DeepEqual(names, []string{"csrftoken", "mid", "sessionid"}) {
		t.Fatalf("names %v", names)
	}
}

func TestNormalizeCookieHeaderOptions(t *testing.T) {
	for name, in := range map[string]string{
		"bare":     "sessionid=S; csrftoken=C",
		"-H":       "curl 'https://x' -H 'Cookie: sessionid=S; csrftoken=C'",
		"--cookie": `curl "https://x" --cookie "sessionid=S; csrftoken=C"`,
	} {
		got, _ := normalizeLoginInput(in)
		want := map[string]string{"sessionid": "S", "csrftoken": "C"}
		if !reflect.DeepEqual(decode(t, got), want) {
			t.Errorf("%s: got %s", name, got)
		}
	}
}

func TestNormalizePassthrough(t *testing.T) {
	for _, in := range []string{"hello", "!ig cancel", "yes"} {
		if got, names := normalizeLoginInput(in); got != in || names != nil {
			t.Errorf("%q changed to %q", in, got)
		}
	}
	got, _ := normalizeLoginInput(`{ "a": "b" }`)
	if got != `{"a":"b"}` {
		t.Errorf("json: %s", got)
	}
}

func TestReadLoginInputJoinsContinuations(t *testing.T) {
	sc := bufio.NewScanner(strings.NewReader("curl 'https://x' \\\n  -b 'sessionid=S' \\\n  -H 'a: b'\nnext\n"))
	u := newUI(io.Discard)
	line, ok := readLoginInput(u, sc)
	if !ok {
		t.Fatal("eof")
	}
	got, names := normalizeLoginInput(line)
	if !reflect.DeepEqual(decode(t, got), map[string]string{"sessionid": "S"}) || len(names) != 1 {
		t.Fatalf("got %q", got)
	}
	if next, _ := readLoginInput(u, sc); next != "next" {
		t.Fatalf("second line %q", next)
	}
}

func TestLoginOutcome(t *testing.T) {
	cases := map[string]loginResult{
		"Logged in as Someone (123)":                       loginOK,
		"Failed to parse input as JSON: invalid character": loginFailed,
		"Login failed: checkpoint required":                loginFailed,
		"Enter a JSON object with your cookies":            loginPending,
		"State update for Someone: `CONNECTED`":            loginPending,
	}
	for in, want := range cases {
		if got := loginOutcome(in); got != want {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
}
