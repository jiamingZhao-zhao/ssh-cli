package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/confirmgate"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

// withConfirm runs op once. If it returns a confirmgate error, the phrase is
// collected (--yes on a TTY, or a typed prompt) and op runs again.
func (a *App) withConfirm(op func(phrase string) error) error {
	err := op("")
	var ce *confirmgate.Error
	if !errors.As(err, &ce) {
		return catalogErr(err)
	}
	phrase, cerr := a.supplyPhrase(ce.Phrase)
	if cerr != nil {
		return cerr
	}
	return catalogErr(op(phrase))
}

func (a *App) supplyPhrase(expect string) (string, error) {
	if a.Yes {
		if !ttyCheck() {
			return "", exitcode.New(exitcode.Denied, "--yes is only valid on an interactive TTY")
		}
		return expect, nil
	}
	if !ttyCheck() {
		return "", exitcode.New(exitcode.Denied, "type %q to confirm; non-interactive callers are refused", expect)
	}
	f, err := openTTY()
	if err != nil {
		return "", exitcode.New(exitcode.Denied, "confirmation requires an interactive TTY")
	}
	defer f.Close()
	if err := confirmTyped(expect, "confirmation", f, f); err != nil {
		return "", err
	}
	return expect, nil
}

func confirmOutflow(yes bool) error {
	return confirmOutflowWithin(yes, 0)
}

func confirmOutflowWithin(yes bool, wait time.Duration) error {
	if yes {
		if !ttyCheck() {
			return exitcode.New(exitcode.Denied, "--yes is only valid on an interactive TTY")
		}
		return nil
	}
	if !ttyCheck() {
		return exitcode.New(exitcode.Denied, "type %q to confirm; non-interactive callers are refused", guard.OutflowPhrase)
	}
	f, err := openTTY()
	if err != nil {
		return exitcode.New(exitcode.Denied, "type %q to confirm; confirmation requires an interactive TTY", guard.OutflowPhrase)
	}
	defer f.Close()
	return confirmTypedWait(guard.OutflowPhrase, "phrase", f, f, wait)
}

func confirmAlias(alias string, yes bool) error {
	return confirmAliasWithin(alias, yes, 0)
}

func confirmAliasWithin(alias string, yes bool, wait time.Duration) error {
	if yes {
		if !ttyCheck() {
			return exitcode.New(exitcode.Denied, "--yes is only valid on an interactive TTY")
		}
		return nil
	}
	if !ttyCheck() {
		return exitcode.New(exitcode.Denied, "host %s requires confirmation; non-interactive callers are refused", alias)
	}
	f, err := openTTY()
	if err != nil {
		return exitcode.New(exitcode.Denied, "host %s requires confirmation on an interactive TTY", alias)
	}
	defer f.Close()
	return confirmTypedWait(alias, "host alias", f, f, wait)
}

func confirmFrom(alias string, in io.Reader, out io.Writer) error {
	return confirmTyped(alias, "host alias", in, out)
}

func confirmTyped(expect, noun string, in io.Reader, out io.Writer) error {
	return confirmTypedWait(expect, noun, in, out, 0)
}

func confirmTypedWait(expect, noun string, in io.Reader, out io.Writer, wait time.Duration) error {
	fmt.Fprintf(out, "type %s %q to confirm: ", noun, expect)
	line, err := readConfirmLine(in, wait)
	if wait > 0 && err != nil && line == "" && strings.Contains(err.Error(), "timed out") {
		return exitcode.New(exitcode.Denied, "confirmation timed out after %s waiting for %s %q; remote command was not started", wait, noun, expect)
	}
	if err != nil && line == "" {
		return exitcode.New(exitcode.Denied, "confirmation failed for %s %s", noun, expect)
	}
	if strings.TrimSpace(line) != expect {
		return exitcode.New(exitcode.Denied, "confirmation did not match %s %q", noun, expect)
	}
	return nil
}

func readConfirmLine(in io.Reader, wait time.Duration) (string, error) {
	if wait <= 0 {
		return bufio.NewReader(in).ReadString('\n')
	}
	type readResult struct {
		line string
		err  error
	}
	done := make(chan readResult, 1)
	go func() {
		line, err := bufio.NewReader(in).ReadString('\n')
		done <- readResult{line, err}
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case result := <-done:
		return result.line, result.err
	case <-timer.C:
		return "", fmt.Errorf("confirmation timed out after %s", wait)
	}
}

func readPassword(in io.Reader, errw io.Writer, fromStdin bool) (string, error) {
	if fromStdin {
		b, err := io.ReadAll(io.LimitReader(in, 1<<20))
		if err != nil {
			return "", err
		}
		s := strings.TrimRight(string(b), "\r\n")
		if s == "" {
			return "", exitcode.New(exitcode.Usage, "empty password on stdin")
		}
		return s, nil
	}
	if !ttyCheck() {
		return "", exitcode.New(exitcode.Usage, "password prompt requires a TTY; use --password-stdin")
	}
	f, err := openTTY()
	if err != nil {
		return "", exitcode.New(exitcode.Usage, "password prompt requires a TTY; use --password-stdin")
	}
	defer f.Close()
	fmt.Fprint(errw, "Password: ")
	b, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(errw)
	if err != nil {
		return "", err
	}
	if len(b) == 0 {
		return "", exitcode.New(exitcode.Usage, "empty password")
	}
	return string(b), nil
}
