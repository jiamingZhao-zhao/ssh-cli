package cli

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"golang.org/x/term"
)

func TestConfirmPromptHonorsTimeout(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() {
		_ = writer.Close()
		_ = reader.Close()
	})
	start := time.Now()
	err := confirmTypedWait("box", "host alias", reader, io.Discard, 40*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "not started") {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("confirmation waited %s", time.Since(start))
	}
}

func TestDefaultTTYIgnoresHiddenConsole(t *testing.T) {
	if term.IsTerminal(int(os.Stdout.Fd())) || term.IsTerminal(int(os.Stderr.Fd())) {
		t.Skip("stdout or stderr is a terminal in this process")
	}
	if defaultTTY() {
		t.Fatal("piped stdout and stderr were treated as an interactive terminal")
	}
}

func TestLoginConfirmFailsWithoutVisibleTerminal(t *testing.T) {
	if term.IsTerminal(int(os.Stdout.Fd())) || term.IsTerminal(int(os.Stderr.Fd())) {
		t.Skip("stdout or stderr is a terminal in this process")
	}
	dir := t.TempDir()
	cfg := &config.Config{Version: 1, Groups: map[string]*config.Group{"ops": {Env: "test", Hosts: map[string]*config.Host{"box": {Host: "192.0.2.1", User: "tester"}}}}}
	if err := config.Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var output, stderr strings.Builder
	code := Execute([]string{"--config", dir, "exec", "-H", "box", "--timeout", "8", "--login", "--", "java", "-version"}, strings.NewReader(""), &output, &stderr)
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("login confirmation waited %s", waited)
	}
	got := output.String() + stderr.String()
	if code != exitcode.Denied || !strings.Contains(got, "interactive TTY") || !strings.Contains(got, "login startup scripts") {
		t.Fatalf("login without a terminal: %d %s", code, got)
	}
}
