package setup

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/HsiuCheYu/quietdm.nvim/internal/browserlogin"
	"github.com/HsiuCheYu/quietdm.nvim/internal/config"
)

// loginTimeout bounds how long a person gets to log in in the browser.
const loginTimeout = 5 * time.Minute

// connectedRE matches the bridge's per-login state word on its own, so that
// DISCONNECTED and TRANSIENT_DISCONNECT do not count as logged in.
var connectedRE = regexp.MustCompile(`\bCONNECTED\b`)

// botReplies sends one command and collects the bot's replies for a short
// while. It is used for the quick, single-answer commands.
func botReplies(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID, cmd string, wait time.Duration) (string, error) {
	since := ""
	if baseline, err := cli.SyncRequest(ctx, 3000, since, "", false, ""); err == nil {
		since = baseline.NextBatch
	}
	if _, err := cli.SendText(ctx, roomID, cmd); err != nil {
		return "", err
	}
	var sb strings.Builder
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		resp, err := cli.SyncRequest(ctx, 2000, since, "", false, "")
		if err != nil {
			return sb.String(), err
		}
		since = resp.NextBatch
		if room, ok := resp.Rooms.Join[roomID]; ok {
			for _, evt := range room.Timeline.Events {
				if evt.Sender == botID && evt.Type == event.EventMessage {
					if c := messageContent(evt); c != nil {
						sb.WriteString(c.Body + "\n")
					}
				}
			}
			if strings.TrimSpace(sb.String()) != "" {
				return sb.String(), nil
			}
		}
	}
	return sb.String(), nil
}

// cancelPending drops any half-finished login in the room. The bridge treats
// the next message as the answer to a pending login prompt, so a command sent
// while one is open would be swallowed as (bad) cookie input.
func cancelPending(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID) {
	_, _ = botReplies(ctx, cli, roomID, botID, "!ig cancel", 3*time.Second)
}

// alreadyLoggedIn asks the bridge whether it holds a working Instagram login.
func alreadyLoggedIn(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID) bool {
	cancelPending(ctx, cli, roomID, botID)
	reply, err := botReplies(ctx, cli, roomID, botID, "!ig list-logins", 6*time.Second)
	return err == nil && connectedRE.MatchString(reply)
}

// cookieSource produces what to hand the bridge's cookie login.
type cookieSource func(ctx context.Context, u *ui) (string, error)

// browserSource opens a browser window and waits for the user to log in.
func browserSource(ctx context.Context, u *ui) (string, error) {
	if u.json {
		u.emit(map[string]any{"t": "login", "state": "browser"})
	} else {
		u.note("已開啟瀏覽器視窗，請在裡面登入 Instagram（登入完成會自動關閉）")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	jar, err := browserlogin.Login(ctx, browserlogin.Options{ProfileDir: filepath.Join(config.StateDir(), "browser")})
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(jar)
	return string(b), nil
}

// stdinSource is for a front end without a browser to offer: it asks for one
// line, `{"input": "<cURL, Cookie header or JSON>"}`, on stdin.
func stdinSource(stdin io.Reader) cookieSource {
	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	return func(ctx context.Context, u *ui) (string, error) {
		u.emit(map[string]any{"t": "login", "state": "need_input"})
		if !sc.Scan() {
			return "", errors.New("stdin closed before a login was provided")
		}
		var msg struct {
			Input string `json:"input"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			return "", fmt.Errorf("bad login input: %w", err)
		}
		text, names := normalizeLoginInput(msg.Input)
		if len(names) > 0 && !hasString(names, "sessionid") {
			return "", errors.New("沒有 sessionid，這大概不是 instagram.com 的 cookie")
		}
		return text, nil
	}
}

// loginWith runs the whole cookie login without asking the user anything
// further: start the flow, get the cookies from src, hand them over and wait
// for the verdict.
func loginWith(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID, u *ui, src cookieSource) error {
	if alreadyLoggedIn(ctx, cli, roomID, botID) {
		u.skip("bridge 已經登入 Instagram")
		return nil
	}
	u.title("登入 Instagram")
	cancelPending(ctx, cli, roomID, botID)

	since := ""
	if baseline, err := cli.SyncRequest(ctx, 3000, since, "", false, ""); err == nil {
		since = baseline.NextBatch
	}
	if _, err := cli.SendText(ctx, roomID, "!ig login instagram"); err != nil {
		return fmt.Errorf("send login: %w", err)
	}

	text, err := src(ctx, u)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(text, "!ig ") {
		text = "!ig " + text
	}
	if _, err := cli.SendText(ctx, roomID, text); err != nil {
		return fmt.Errorf("send cookies: %w", err)
	}
	u.done("已把登入資料交給 bridge，等它確認")

	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := cli.SyncRequest(ctx, 5000, since, "", false, "")
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("waiting for bridge bot: %w", err)
		}
		since = resp.NextBatch
		room, ok := resp.Rooms.Join[roomID]
		if !ok {
			continue
		}
		for _, evt := range room.Timeline.Events {
			if evt.Sender != botID || evt.Type != event.EventMessage {
				continue
			}
			c := messageContent(evt)
			if c == nil {
				continue
			}
			printBotMessage(u, c.Body)
			switch loginOutcome(c.Body) {
			case loginOK:
				u.done("Instagram 登入成功")
				return nil
			case loginFailed:
				return fmt.Errorf("bridge 拒絕了這次登入：%s", firstLine(c.Body))
			}
		}
	}
	return errors.New("bridge 太久沒有回應")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// messageContent returns an event's message content. Events read straight
// from SyncRequest (not through a Syncer) arrive with their content still
// raw, and AsMessage on that yields an empty body.
func messageContent(evt *event.Event) *event.MessageEventContent {
	if evt.Content.Parsed == nil {
		if err := evt.Content.ParseRaw(evt.Type); err != nil {
			return nil
		}
	}
	return evt.Content.AsMessage()
}

var loginIDRE = regexp.MustCompile("`(\\d+)`")

// ownGhostIDs asks the bridge which remote accounts are logged in and returns
// the Matrix user IDs of their ghosts. A bridge shows what the user types on
// their phone as sent by that ghost, so the daemon has to know it is them.
func ownGhostIDs(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID, serverName string) []string {
	cancelPending(ctx, cli, roomID, botID)
	reply, err := botReplies(ctx, cli, roomID, botID, "!ig list-logins", 6*time.Second)
	if err != nil {
		return nil
	}
	var out []string
	for _, m := range loginIDRE.FindAllStringSubmatch(reply, -1) {
		out = append(out, "@instagram_"+m[1]+":"+serverName)
	}
	return out
}
