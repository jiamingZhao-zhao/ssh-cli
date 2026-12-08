package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/confirmgate"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

// confirmationHandoff leaves the command and gate untouched. Only the
// read-only policy inspection command is rendered, never the original argv.
func confirmationHandoff(host config.ResolvedHost, goos string) string {
	terminal := "a visible terminal"
	if goos == "windows" {
		terminal = "a visible CMD or PowerShell window"
	}
	hint := fmt.Sprintf("remote operation was not started; hand off to an operator in %s to review and type host alias %q for environment %q at the confirmation prompt", terminal, host.Alias, host.EnvName)
	if safeHandoffSelector(host.Alias) && safeHandoffSelector(host.EnvName) && safeHandoffSelector(host.Group) {
		hint += fmt.Sprintf(". Inspect locally (use the same --config if set): ssh-cli policy show -H %s --group %s --env %s", host.Alias, host.Group, host.EnvName)
	}
	return hint
}

// Limit copyable selectors to words that are literal in POSIX shells, CMD,
// and PowerShell, and cannot be mistaken for flags.
func safeHandoffSelector(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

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
