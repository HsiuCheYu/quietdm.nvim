package setup

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

// ui renders the wizard's progress. Colour and in-place line rewriting are
// only used when the output is a terminal and NO_COLOR is unset, so logs and
// pipes stay plain text.
type ui struct {
	out io.Writer
	tty bool
}

func newUI(out io.Writer) *ui {
	u := &ui{out: out}
	if f, ok := out.(*os.File); ok && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			u.tty = true
		}
	}
	return u
}

func (u *ui) paint(code, s string) string {
	if !u.tty {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *ui) bold(s string) string  { return u.paint("1", s) }
func (u *ui) dim(s string) string   { return u.paint("2", s) }
func (u *ui) green(s string) string { return u.paint("32", s) }
func (u *ui) cyan(s string) string  { return u.paint("36", s) }
func (u *ui) warn(s string) string  { return u.paint("33", s) }
func (u *ui) red(s string) string   { return u.paint("31", s) }

func (u *ui) title(s string) {
	fmt.Fprintf(u.out, "\n%s\n\n", u.bold(s))
}

func (u *ui) done(format string, args ...any) {
	fmt.Fprintf(u.out, "  %s %s\n", u.green("✓"), fmt.Sprintf(format, args...))
}

func (u *ui) skip(format string, args ...any) {
	fmt.Fprintf(u.out, "  %s %s\n", u.dim("–"), u.dim(fmt.Sprintf(format, args...)))
}

func (u *ui) note(format string, args ...any) {
	fmt.Fprintf(u.out, "  %s\n", u.dim(fmt.Sprintf(format, args...)))
}

// step runs fn with a buffer standing in for docker's own (very noisy) pull
// and container-state output. On success only a single line is left behind;
// on failure the captured output is dumped so nothing is hidden when it
// matters.
func (u *ui) step(label string, fn func(out io.Writer) error) error {
	if u.tty {
		fmt.Fprintf(u.out, "  %s %s", u.cyan("…"), label)
	}
	var buf bytes.Buffer
	err := fn(&buf)
	if u.tty {
		fmt.Fprint(u.out, "\r\x1b[2K")
	}
	if err != nil {
		fmt.Fprintf(u.out, "  %s %s\n", u.red("✗"), label)
		if buf.Len() > 0 {
			fmt.Fprintln(u.out, u.dim(buf.String()))
		}
		return err
	}
	u.done("%s", label)
	return nil
}

func (u *ui) warn2(msg string) {
	fmt.Fprintf(u.out, "  %s %s\n", u.warn("!"), msg)
}
