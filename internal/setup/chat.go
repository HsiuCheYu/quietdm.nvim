package setup

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// bridgeBotLocalpart is the mautrix-meta Instagram bridge's own bot account,
// fixed by the bridge itself (docs/self-host.md "四、登入 Instagram").
const bridgeBotLocalpart = "instagrambot"

// findOrCreateBridgeDM returns the 1:1 room with the bridge bot, reusing one
// from a previous run instead of opening a duplicate.
func findOrCreateBridgeDM(ctx context.Context, cli *mautrix.Client, botID id.UserID) (id.RoomID, error) {
	joined, err := cli.JoinedRooms(ctx)
	if err != nil {
		return "", fmt.Errorf("list joined rooms: %w", err)
	}
	for _, roomID := range joined.JoinedRooms {
		// Members (unlike JoinedMembers) also lists invitees. A previous run
		// may have invited the bot while the bridge was still down; treating
		// that room as absent made every re-run open another DM, and only
		// one of them ends up as the bridge's management room.
		members, err := cli.Members(ctx, roomID)
		if err != nil {
			continue
		}
		total, hasBot := 0, false
		for _, evt := range members.Chunk {
			m := evt.Content.AsMember()
			if m.Membership != event.MembershipJoin && m.Membership != event.MembershipInvite {
				continue
			}
			total++
			if evt.GetStateKey() == string(botID) {
				hasBot = true
			}
		}
		if hasBot && total == 2 {
			return roomID, nil
		}
	}
	resp, err := cli.CreateRoom(ctx, &mautrix.ReqCreateRoom{
		Preset:   "trusted_private_chat",
		Invite:   []id.UserID{botID},
		IsDirect: true,
	})
	if err != nil {
		return "", fmt.Errorf("open DM with %s: %w", botID, err)
	}
	return resp.RoomID, nil
}

// runBridgeLogin starts the bridge's cookie login ("!ig login instagram": the
// bare command only answers with a menu of flows, and the prefix is needed
// outside the management room and accepted inside it) and then relays: what
// the bot says is printed (no keyword matching — the bridge's own prompt
// wording is free to change), and what the user pastes is normalised
// (cURL / Cookie header / JSON all work, see normalizeLoginInput), prefixed
// and sent back. Cookie values are never printed or logged here.
//
// The loop ends when the user enters a blank line or "/done" — not by
// parsing the bot's replies — or when ctx is cancelled (Ctrl-C).
func runBridgeLogin(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID, u *ui, stdin io.Reader) error {
	u.title("登入 Instagram")
	u.note("1. 在瀏覽器登入 instagram.com，開開發者工具的 Network，重新整理頁面")
	u.note("2. 對任一個送往 www.instagram.com 的請求按右鍵 → Copy → Copy as cURL")
	u.note("3. 回到這裡直接按 Enter —— 我會從剪貼簿讀，不會把 cookie 顯示出來")
	u.note("（讀不到剪貼簿時，整段貼上也行，多行沒關係；JSON、Cookie 標頭也接受。）")
	u.note("送出後，空白行或 /done 結束；Ctrl-C 隨時中斷。")
	fmt.Fprintln(u.out)

	if _, err := cli.SendText(ctx, roomID, "!ig login instagram"); err != nil {
		return fmt.Errorf("send login: %w", err)
	}

	since := ""
	if baseline, err := cli.SyncRequest(ctx, 5000, since, "", false, ""); err == nil {
		// Only react to what happens after the login command was sent, not
		// the room's entire join/invite history.
		since = baseline.NextBatch
	}

	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	sent := false
	awaiting := false
	var awaitUntil time.Time
	for {
		if u.tty {
			fmt.Fprintf(u.out, "  %s", u.dim("… 等 bridge 回覆"))
		}
		resp, err := cli.SyncRequest(ctx, 30000, since, "", false, "")
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("waiting for bridge bot: %w", err)
		}
		since = resp.NextBatch

		room, ok := resp.Rooms.Join[roomID]
		quiet := !ok || len(room.Timeline.Events) == 0
		if u.tty {
			fmt.Fprint(u.out, "\r\x1b[2K")
		}
		// Right after sending the cookie the bridge needs a moment, and may
		// answer in several messages; keep waiting instead of asking for
		// another Enter, until it succeeds, fails, or goes quiet for too long.
		if quiet {
			if !awaiting || time.Now().Before(awaitUntil) {
				continue // long-poll timeout, nothing new yet
			}
			u.warn2("bridge 太久沒回應；可以再貼一次，或照 Ctrl-C 結束。")
		} else {
			outcome := loginPending
			for _, evt := range room.Timeline.Events {
				if evt.Sender != botID || evt.Type != event.EventMessage {
					continue
				}
				if content := messageContent(evt); content != nil {
					printBotMessage(u, content.Body)
					if o := loginOutcome(content.Body); o != loginPending {
						outcome = o
					}
				}
			}
			if awaiting {
				switch outcome {
				case loginOK:
					fmt.Fprintln(u.out)
					u.done("登入成功。接下來 bridge 會自己把 IG 對話一個一個變成房間。")
					return nil
				case loginPending:
					continue
				}
			}
		}
		awaiting = false

		line, ok := readLoginInput(u, scanner)
		for {
			if !ok {
				return fmt.Errorf("stdin closed before bridge login finished")
			}
			if line == "/done" || (line == "" && sent) {
				fmt.Fprintln(u.out)
				u.note("結束等待；接下來 bridge 會自己把 IG 對話一個一個變成房間。")
				return nil
			}
			fromClipboard := false
			if line == "" {
				// Nothing typed yet: read the clipboard, so the cookie
				// never has to be pasted into (and echoed by) the terminal.
				line = clipboardText(ctx)
				fromClipboard = true
			}
			text, names := normalizeLoginInput(line)
			submitted := false
			switch {
			case len(names) > 0 && !hasString(names, "sessionid"):
				u.warn2("沒有 sessionid，這大概不是 instagram.com 的 cookie（Facebook 的不行）。")
			case fromClipboard && len(names) == 0:
				u.warn2("剪貼簿裡沒有 cookie。先複製 Copy as cURL，再按 Enter。")
			default:
				if len(names) > 0 {
					u.done("解析到 %d 個 cookie：%s", len(names), strings.Join(names, ", "))
				}
				// Outside the management room the bridge only reads login
				// input that carries the command prefix; inside it the
				// prefix is harmless.
				if !strings.HasPrefix(text, "!ig ") {
					text = "!ig " + text
				}
				if _, err := cli.SendText(ctx, roomID, text); err != nil {
					return fmt.Errorf("send reply: %w", err)
				}
				sent, submitted = true, true
				awaiting, awaitUntil = true, time.Now().Add(90*time.Second)
				u.done("已送出，等 bridge 回覆")
			}
			if submitted {
				break
			}
			line, ok = readLoginInput(u, scanner)
		}
	}
}

// readLoginInput prompts for one logical input. A cURL command copied from
// devtools spans many lines joined by trailing backslashes, so those are
// stitched back into one string before it is returned. ok is false on EOF.
func readLoginInput(u *ui, sc *bufio.Scanner) (line string, ok bool) {
	fmt.Fprintf(u.out, "%s ", u.cyan("❯"))
	if !sc.Scan() {
		return "", false
	}
	var b strings.Builder
	cur := strings.TrimSpace(sc.Text())
	b.WriteString(cur)
	for strings.HasSuffix(cur, "\\") && sc.Scan() {
		b.WriteString("\n")
		cur = strings.TrimSpace(sc.Text())
		b.WriteString(cur)
	}
	return strings.TrimSpace(b.String()), true
}

// printBotMessage shows what the bridge bot said, indented and dimmed so it
// is easy to tell apart from the wizard's own lines.
func printBotMessage(u *ui, body string) {
	if u.json {
		u.emit(map[string]any{"t": "bot", "msg": strings.TrimSpace(body)})
		return
	}
	for _, l := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		// The bridge warns that this is not the management room and that
		// input needs the prefix; the wizard always adds it, so that line
		// would only confuse.
		if strings.Contains(l, "This is not your management room") {
			continue
		}
		fmt.Fprintf(u.out, "  %s %s\n", u.dim("bot ▸"), l)
	}
}

func hasString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// aliasSkeleton proposes [aliases] entries from every room the account has
// joined besides the bootstrap DM with the bridge bot itself, using whatever
// display name the puppet already carries. Best-effort: any failure here
// just leaves an entry (or the whole map) empty rather than failing setup.
func aliasSkeleton(ctx context.Context, cli *mautrix.Client, botID id.UserID) map[string]string {
	aliases := map[string]string{}
	joined, err := cli.JoinedRooms(ctx)
	if err != nil {
		return aliases
	}
	for _, roomID := range joined.JoinedRooms {
		members, err := cli.JoinedMembers(ctx, roomID)
		if err != nil {
			continue
		}
		for uid, member := range members.Joined {
			if uid == cli.UserID || uid == botID || member.DisplayName == "" {
				continue
			}
			aliases[string(uid)] = member.DisplayName
		}
	}
	return aliases
}

type loginResult int

const (
	loginPending loginResult = iota
	loginOK
	loginFailed
)

// loginOutcome is a best-effort read of the bridge's reply, used only to
// decide whether to stop waiting for more messages. Anything it does not
// recognise counts as "still going", so a reworded bridge degrades to
// waiting for the timeout rather than to a wrong answer.
func loginOutcome(body string) loginResult {
	lower := strings.ToLower(body)
	switch {
	case strings.Contains(lower, "logged in as"):
		return loginOK
	case strings.Contains(lower, "failed"), strings.Contains(lower, "error"), strings.Contains(lower, "invalid"):
		return loginFailed
	}
	return loginPending
}
