package setup

import (
	"encoding/json"
	"sort"
	"strings"
)

// normalizeLoginInput turns whatever the user pasted for the bridge's cookie
// login into the single-line JSON object the bridge accepts. It understands a
// JSON object (passed through), a cURL command copied from devtools (the
// cookies are taken from -b/--cookie or a Cookie header), and a bare
// "name=value; name=value" Cookie header. Anything else is returned
// unchanged, so a reply to some other bot question still goes through.
//
// The second result lists cookie names only; values are never reported.
func normalizeLoginInput(raw string) (text string, names []string) {
	raw = strings.TrimSpace(raw)
	switch {
	case raw == "":
		return "", nil
	case strings.HasPrefix(raw, "{"):
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil {
			for k := range m {
				names = append(names, k)
			}
			sort.Strings(names)
			b, _ := json.Marshal(m)
			return string(b), names
		}
		return raw, nil
	}

	header := ""
	if isCurl(raw) {
		header = cookieHeaderFromCurl(raw)
	} else if looksLikeCookieHeader(raw) {
		header = raw
	}
	if header == "" {
		return raw, nil
	}
	jar := parseCookieHeader(header)
	if len(jar) == 0 {
		return raw, nil
	}
	for k := range jar {
		names = append(names, k)
	}
	sort.Strings(names)
	b, _ := json.Marshal(jar)
	return string(b), names
}

func isCurl(s string) bool {
	return strings.HasPrefix(s, "curl ") || strings.HasPrefix(s, "curl\t")
}

func looksLikeCookieHeader(s string) bool {
	if strings.ContainsAny(s, "\n\r") || strings.HasPrefix(s, "!") {
		return false
	}
	first := strings.SplitN(s, ";", 2)[0]
	k, _, ok := strings.Cut(first, "=")
	return ok && k != "" && !strings.ContainsAny(k, " \t\"'{}")
}

// parseCookieHeader splits "a=1; b=2" into a map. Cookie values are kept
// exactly as sent (still percent-encoded), because that is what the site
// expects back. Empty values and the cosmetic "wd" viewport cookie are
// dropped.
func parseCookieHeader(h string) map[string]string {
	jar := map[string]string{}
	for _, part := range strings.Split(h, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || k == "" || v == "" || k == "wd" {
			continue
		}
		jar[k] = v
	}
	return jar
}

// cookieHeaderFromCurl pulls the cookie string out of a cURL command line.
func cookieHeaderFromCurl(cmd string) string {
	args := shellSplit(cmd)
	for i, a := range args {
		switch {
		case (a == "-b" || a == "--cookie") && i+1 < len(args):
			return args[i+1]
		case strings.HasPrefix(a, "--cookie="):
			return strings.TrimPrefix(a, "--cookie=")
		case (a == "-H" || a == "--header") && i+1 < len(args):
			if name, val, ok := strings.Cut(args[i+1], ":"); ok && strings.EqualFold(strings.TrimSpace(name), "cookie") {
				return strings.TrimSpace(val)
			}
		}
	}
	return ""
}

// shellSplit is a minimal POSIX-ish tokenizer: single quotes are literal,
// double quotes allow backslash escapes, and a backslash-newline continues
// the line.
func shellSplit(s string) []string {
	var (
		out   []string
		cur   strings.Builder
		inTok bool
		quote rune
	)
	flush := func() {
		if inTok {
			out = append(out, cur.String())
			cur.Reset()
			inTok = false
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteRune(c)
			}
		case quote == '"':
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\' || rs[i+1] == '$' || rs[i+1] == '`'):
				i++
				cur.WriteRune(rs[i])
			default:
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote = c
			inTok = true
		case c == '\\' && i+1 < len(rs):
			i++
			if rs[i] == '\n' {
				continue
			}
			if rs[i] == '\r' && i+1 < len(rs) && rs[i+1] == '\n' {
				i++
				continue
			}
			cur.WriteRune(rs[i])
			inTok = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			flush()
		default:
			cur.WriteRune(c)
			inTok = true
		}
	}
	flush()
	return out
}
