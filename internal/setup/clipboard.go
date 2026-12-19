package setup

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// clipboardText returns the system clipboard's text, or "" when no clipboard
// tool is available. It is only ever fed to normalizeLoginInput; the content
// is never printed.
func clipboardText(ctx context.Context) string {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = [][]string{{"pbpaste"}}
	case "windows":
		candidates = [][]string{{"powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw"}}
	default:
		candidates = [][]string{
			{"wl-paste", "--no-newline"},
			{"xclip", "-o", "-selection", "clipboard"},
			{"xsel", "-ob"},
		}
	}
	for _, c := range candidates {
		path, err := exec.LookPath(c[0])
		if err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		out, err := exec.CommandContext(cctx, path, c[1:]...).Output()
		cancel()
		if err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}
