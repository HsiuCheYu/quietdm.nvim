package setup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/id"

	"github.com/HsiuCheYu/quietdm.nvim/internal/browserlogin"
	"github.com/HsiuCheYu/quietdm.nvim/internal/config"
)

// Options configures a run of `quietdmd setup`.
type Options struct {
	// DockerDir is where the compose stack, its .env and data/ volumes live.
	DockerDir string
	// ServerName becomes the domain part of every MXID this wizard creates.
	// Fixed rather than prompted for: docs/self-host.md notes the value is
	// arbitrary, since this homeserver never federates.
	ServerName string
	// ConfigPath is where config.toml is written.
	ConfigPath string
	// TokenPath is where the daemon's own access token is written (0600).
	TokenPath string
	// Force overwrites an existing config.toml instead of leaving it alone.
	Force bool

	// JSON makes the wizard print one JSON event per line instead of
	// human-readable text, and never prompt on the terminal.
	JSON bool
	// Browser opts in to logging in through a browser window. Off by
	// default: the paste-a-cURL login is the supported path.
	Browser bool

	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
}

func (o *Options) setDefaults() {
	if o.DockerDir == "" {
		o.DockerDir = config.SelfHostDir()
	}
	if o.ServerName == "" {
		o.ServerName = "quietdm.local"
	}
	if o.ConfigPath == "" {
		o.ConfigPath = config.DefaultConfigPath()
	}
	if o.TokenPath == "" {
		o.TokenPath = filepath.Join(config.StateDir(), "token")
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.Stdin == nil {
		o.Stdin = os.Stdin
	}
}

// homeserverURL is fixed: this compose stack only ever binds Synapse to
// 127.0.0.1:8008 (contrib/docker/compose.yaml), and self-host.md's own
// "唯一的 client 是同一台機器上的 quietdmd" design means there is nothing to
// point it at instead.
const homeserverURL = "http://localhost:8008"

// Run drives the whole self-hosting + IG-login walkthrough that
// docs/self-host.md and docs/matrix-setup.md otherwise have the user do by
// hand. Every phase below is idempotent, so interrupting it (Ctrl-C, a
// crashed container, a failed image pull) and running `quietdmd setup` again
// resumes rather than starts over.
func Run(ctx context.Context, opts Options) error {
	opts.setDefaults()
	u := newUI(opts.Stdout)
	if opts.JSON {
		u = newJSONUI(opts.Stdout)
	}

	if err := preflight(ctx); err != nil {
		return err
	}

	u.title("quietdm setup")

	var dbPassword string
	if err := u.step("準備自架堆疊 "+opts.DockerDir, func(io.Writer) (err error) {
		dbPassword, err = materializeStack(opts.DockerDir)
		return err
	}); err != nil {
		return err
	}
	if err := u.step("產生 Synapse 設定", func(w io.Writer) error {
		return ensureSynapseConfig(ctx, opts.DockerDir, opts.ServerName, dbPassword, w, w)
	}); err != nil {
		return err
	}
	if err := u.step("啟動 Postgres 與 Synapse", func(w io.Writer) error {
		return startSynapse(ctx, opts.DockerDir, homeserverURL, w, w)
	}); err != nil {
		return err
	}

	adminMXID, token, err := ensureDaemonAccount(ctx, opts, u)
	if err != nil {
		return err
	}

	if err := u.step("產生 bridge 設定", func(w io.Writer) error {
		return ensureBridgeConfig(ctx, opts.DockerDir, opts.ServerName, adminMXID, w, w)
	}); err != nil {
		return err
	}
	if err := u.step("確認 bridge 註冊檔", func(w io.Writer) error {
		return ensureBridgeRegistration(ctx, opts.DockerDir, homeserverURL, w, w)
	}); err != nil {
		return err
	}
	if err := u.step("啟動 bridge", func(w io.Writer) error {
		return startBridge(ctx, opts.DockerDir, w, w)
	}); err != nil {
		return err
	}

	cli, err := mautrix.NewClient(homeserverURL, adminMXID, token)
	if err != nil {
		return fmt.Errorf("matrix client: %w", err)
	}

	botID := id.NewUserID(bridgeBotLocalpart, opts.ServerName)
	var roomID id.RoomID
	if err := u.step("跟 bridge bot 開房間", func(io.Writer) (err error) {
		roomID, err = findOrCreateBridgeDM(ctx, cli, botID)
		return err
	}); err != nil {
		return err
	}
	if err := bridgeLogin(ctx, cli, roomID, botID, u, opts); err != nil {
		return err
	}

	aliases := aliasSkeleton(ctx, cli, botID)

	own := ownGhostIDs(ctx, cli, roomID, botID, opts.ServerName)
	content, err := renderConfig(homeserverURL, adminMXID, opts.TokenPath, aliases, own)
	if err != nil {
		return err
	}
	writtenPath, err := writeConfigFile(opts.ConfigPath, opts.Force, content)
	if err != nil {
		return err
	}

	printSummary(u, opts, writtenPath, len(aliases))
	return nil
}

// ensureDaemonAccount reuses an existing, still-valid token if one is on
// disk, and only registers a fresh internal admin account and logs in when
// there is none. The account's username and password are never written
// anywhere, so a failure between registering and logging in cannot be
// resumed onto the same account — a re-run just registers a new one. That is
// harmless: the orphaned account has no rooms and is not reachable from
// outside quietdmd setup.
func ensureDaemonAccount(ctx context.Context, opts Options, u *ui) (id.UserID, string, error) {
	if token, ok := readExistingToken(opts.TokenPath); ok {
		if cli, err := mautrix.NewClient(homeserverURL, "", token); err == nil {
			if whoami, err := cli.Whoami(ctx); err == nil {
				u.skip("已經有可用的 access token，跳過建立帳號")
				return whoami.UserID, token, nil
			}
		}
	}

	secret, err := registrationSharedSecret(opts.DockerDir)
	if err != nil {
		return "", "", err
	}
	_, password, adminMXID, err := registerAdmin(ctx, homeserverURL, opts.ServerName, secret)
	if err != nil {
		return "", "", err
	}

	cli, err := mautrix.NewClient(homeserverURL, "", "")
	if err != nil {
		return "", "", fmt.Errorf("matrix client: %w", err)
	}
	resp, err := cli.Login(ctx, &mautrix.ReqLogin{
		Type: mautrix.AuthTypePassword,
		Identifier: mautrix.UserIdentifier{
			Type: mautrix.IdentifierTypeUser,
			User: adminMXID.Localpart(),
		},
		Password:                 password,
		InitialDeviceDisplayName: "quietdm",
	})
	if err != nil {
		return "", "", fmt.Errorf("login as daemon account: %w", err)
	}
	if err := writeTokenFile(opts.TokenPath, resp.AccessToken); err != nil {
		return "", "", err
	}
	u.done("建立內部 Matrix 帳號並取得 device token")
	return resp.UserID, resp.AccessToken, nil
}

func readExistingToken(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	token := trimNewline(string(data))
	if token == "" {
		return "", false
	}
	return token, true
}

func trimNewline(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func printSummary(u *ui, opts Options, configPath string, aliasCount int) {
	u.title("完成")
	u.done("設定檔　%s", configPath)
	u.done("token 檔 %s", opts.TokenPath)
	if aliasCount > 0 {
		u.done("自動找到 %d 個對話，已預先填進 [aliases]", aliasCount)
	}
	fmt.Fprintln(u.out)
	fmt.Fprintln(u.out, u.bold("接下來"))
	u.note("quietdmd -config %s -v", configPath)
	u.note("或照 contrib/systemd/quietdmd.service 設成長期跑的服務。")
	u.note("nvim 那邊記得自己在 setup{} 裡選一個 panic_key —— 這個沒辦法幫你決定。")
}

// bridgeLogin picks how to log the bridge into Instagram: a browser window
// when one is available, a pasted cookie otherwise.
func bridgeLogin(ctx context.Context, cli *mautrix.Client, roomID id.RoomID, botID id.UserID, u *ui, opts Options) error {
	_, haveBrowser := browserlogin.Find()
	switch {
	case opts.Browser && haveBrowser:
		return loginWith(ctx, cli, roomID, botID, u, browserSource)
	case opts.JSON:
		return loginWith(ctx, cli, roomID, botID, u, stdinSource(opts.Stdin))
	default:
		if alreadyLoggedIn(ctx, cli, roomID, botID) {
			u.skip("bridge 已經登入 Instagram")
			return nil
		}
		return runBridgeLogin(ctx, cli, roomID, botID, u, opts.Stdin)
	}
}
