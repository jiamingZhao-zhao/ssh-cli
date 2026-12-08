package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

func (a *App) execCmd() *cobra.Command {
	var timeout string
	var script string
	var fromStdin bool
	var allowOutflow bool
	var parallel int
	var forwardStdin bool
	var login bool
	cmd := &cobra.Command{
		Use:   "exec [--] <command>",
		Short: "Run a remote command",
		Long: `Run a command on the selected host.

Transmission depends on how many arguments follow --.

  One argument is a remote shell script and is sent unchanged. The remote
  non-interactive shell parses it once, so pipes, redirects and quotes in that string
  are shell syntax:
    ssh-cli exec -H main -- "df -h / | head"
    ssh-cli exec -H main -- "curl -d '{\"k\":\"v\"}' http://127.0.0.1/api"

  Two or more arguments are an argv array. ssh-cli POSIX-single-quotes any
  element that the shell would otherwise reinterpret, then joins them. The
  remote non-interactive shell parses that line once and executes the restored argv.
  Quotes, spaces and metacharacters inside an argument are data, not syntax,
  and are not parsed a second time:
    ssh-cli exec -H main -- sh -c 'mkdir -p /a /b'
    ssh-cli exec -H main -- curl -d '{"k":"v"}' http://127.0.0.1/api

  A plain command whose words are all literal is unchanged:
    ssh-cli exec -H main -- systemctl status nginx

  PowerShell: use single quotes to send a remote variable without local expansion:
    ssh-cli exec -H main -- 'echo $PATH'
  cmd.exe: use double quotes to pass a whole command as one argument:
    ssh-cli exec -H main -- "echo $PATH"
  For simple commands, separate arguments work in either shell:
    ssh-cli exec -H main -- systemctl status nginx

  Agent mode with no command reads the remote script from stdin, so a local
  PowerShell pipeline does not parse |, $0 or braces before ssh-cli sees them.
  A JSON object {"script":"..."} uses that field; any other stdin text is the
  script. --script and --stdin remain available. Do not put the remote script
  on the agent command line when it contains shell syntax.

SSH does not request a login shell by default. --login explicitly runs Bash
as a non-interactive login shell, which can load /etc/profile. It is direct-only,
denied in readonly, and requires host confirmation in standard mode.
If stdout and stderr are not a terminal, that confirmation fails immediately
instead of waiting on a console the caller cannot see. A positive --timeout
also bounds the prompt; the remote command is not started while it is waiting.
Non-interactive and agent calls default to a 30s timeout; set --timeout 0
explicitly to disable the command deadline. A timeout does not prove remote exit.

--forward-stdin copies local stdin to that remote command (for example
crontab -). It is direct-only: one host, not --daemon, and not combined
with --script or --stdin. --script and --stdin still send a script body.

policy show -H <host> lists the gates before you run a command. It does
not connect. Eligible readonly calls automatically reuse a local connection
when the output has a total limit of at most 65536 bytes per stream and the
timeout is positive and at most 1h. Other calls remain direct. --direct forces
direct SSH; --auto-daemon explicitly requests the historical reuse behavior.
An automatic startup failure can fall back only before dispatch. No command is
retried or sent again after dispatch.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.MaxLineBytes < 0 || a.MaxOutputBytes < 0 {
				return exitcode.New(exitcode.Usage, "output limits must be non-negative")
			}
			if err := a.rejectYesWithoutTTY(); err != nil {
				return err
			}
			sources := 0
			if len(args) > 0 {
				sources++
			}
			if script != "" {
				sources++
			}
			if fromStdin {
				sources++
			}
			implicitScript := false
			if sources == 0 && a.AgentProfile {
				fromStdin = true
				implicitScript = true
				sources = 1
			}
			if sources != 1 {
				return exitcode.New(exitcode.Usage, "provide exactly one of a command, --script, or --stdin; agent mode with no command reads stdin, including JSON {\"script\":\"...\"}")
			}
			if forwardStdin && (script != "" || fromStdin) {
				return exitcode.New(exitcode.Usage, "--forward-stdin cannot be combined with --script or --stdin")
			}
			if forwardStdin && a.UseDaemon {
				return exitcode.New(exitcode.Usage, "--forward-stdin is not available with --daemon")
			}
			var command string
			var scriptBody string
			remote := ""
			var warnings []string
			switch {
			case script != "":
				body, err := readScriptFile(script)
				if err != nil {
					return exitcode.New(exitcode.Usage, "%s", err.Error())
				}
				scriptBody = body
				command = body
				remote = shellForScript(body)
			case fromStdin:
				b, err := io.ReadAll(io.LimitReader(a.In, 8<<20))
				if err != nil {
					return err
				}
				scriptBody, err = agentScriptBody(string(b), a.AgentProfile, implicitScript)
				if err != nil {
					return err
				}
				command = scriptBody
				remote = shellForScript(scriptBody)
			default:
				command = shellCommand(args)
				remote = command
				warnings = a.warnMSYS(args)
				if warning := cmdSingleQuoteWarning(runtime.GOOS, args); warning != "" {
					fmt.Fprintf(a.Err, "warning: %s\n", warning)
					warnings = append(warnings, warning)
				}
			}
			if strings.TrimSpace(command) == "" {
				return exitcode.New(exitcode.Usage, "empty command")
			}
			dur, err := parseTimeout(timeout)
			if err != nil {
				return exitcode.New(exitcode.Usage, "%s", err.Error())
			}
			input, fromTerminal := a.In.(*os.File)
			output, toTerminal := a.Out.(*os.File)
			interactive := fromTerminal && toTerminal && term.IsTerminal(int(input.Fd())) && term.IsTerminal(int(output.Fd()))
			if !cmd.Flags().Changed("timeout") && (a.AgentProfile || !interactive || login) {
				dur = 30 * time.Second
			}
			if login && (a.UseDaemon || a.RequestAuto) {
				return exitcode.New(exitcode.Usage, "--login requires direct SSH; remove --daemon or --auto-daemon")
			}
			if parallel < 1 || parallel > guard.MaxParallel {
				return exitcode.New(exitcode.Usage, "--parallel must be from 1 to %d", guard.MaxParallel)
			}
			auditedCommand := command
			if login {
				auditedCommand = "[login shell] " + command
				remote = shellCommand([]string{"bash", "-lc", remote})
			}
			meta := a.auditMeta(audit.OpExec, auditedCommand, "", "")
			cfg, hosts, err := a.loadSelection()
			if err != nil {
				a.auditSelectionError(meta, hosts, err)
				return err
			}
			if parallel > 1 && len(hosts) > guard.MaxBatchHosts {
				return exitcode.New(exitcode.Usage, "at most %d hosts", guard.MaxBatchHosts)
			}
			if forwardStdin && (parallel > 1 || len(hosts) != 1) {
				return exitcode.New(exitcode.Usage, "--forward-stdin requires exactly one host and --parallel 1")
			}
			var stdin io.Reader
			if forwardStdin {
				stdin = a.In
			}
			plan, err := a.plan(cfg, hosts, meta, func(eff guard.Effective) guard.Decision {
				dec := guard.Decide(eff, command)
				if login && eff.Mode == config.ModeReadonly {
					dec.Allowed = false
					dec.Findings = append(dec.Findings, guard.Finding{Layer: "mode", Kind: "deny", Detail: "readonly refuses login startup scripts; use an allowed command with an explicit executable path"})
				} else if login && dec.Allowed && eff.Mode == config.ModeStandard {
					dec.NeedsConfirm = true
					dec.Findings = append(dec.Findings, guard.Finding{Layer: "mode", Kind: "confirm", Detail: "login startup scripts require host confirmation"})
				}
				return dec
			})
			if err != nil {
				return err
			}
			if err := a.prepareExecReuse(plan, script != "", fromStdin, forwardStdin, allowOutflow, dur); err != nil {
				return err
			}
			return a.runAll(meta, plan, remote, scriptBody, dur, allowOutflow, parallel, stdin, warnings)
		},
	}
	cmd.Flags().StringVar(&timeout, "timeout", "", "command timeout (non-interactive default 30s; 0 disables the command deadline)")
	cmd.Flags().BoolVar(&login, "login", false, "run via a non-interactive Bash login shell (direct SSH; no visible terminal fails immediately, positive --timeout bounds the prompt)")
	cmd.Flags().StringVar(&script, "script", "", "read the remote script from a file")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "read the remote script from stdin")
	cmd.Flags().BoolVar(&allowOutflow, "allow-outflow", false, "return stdout and stderr from a noDataOutflow env; requires typing outflow")
	cmd.Flags().BoolVar(&forwardStdin, "forward-stdin", false, "copy local stdin to the remote command (one host; not with --daemon, --script, or --stdin)")
	cmd.Flags().IntVar(&parallel, "parallel", 1, "run up to N selected hosts at once (1-4); above 1, at most 16 hosts")
	return cmd
}

type execResult struct {
	Connection       connectionInfo `json:"connection"`
	Guidance         *guidance      `json:"guidance,omitempty"`
	Truncated        bool           `json:"truncated,omitempty"`
	OmittedBytes     int            `json:"omittedBytes,omitempty"`
	Host             string         `json:"host"`
	Group            string         `json:"group"`
	Env              string         `json:"env"`
	ExitCode         int            `json:"exitCode"`
	Status           string         `json:"status"`
	Outcome          string         `json:"outcome"`
	RetrySafe        bool           `json:"retrySafe"`
	Stdout           string         `json:"stdout"`
	Stderr           string         `json:"stderr"`
	StdoutSuppressed bool           `json:"stdoutSuppressed,omitempty"`
	Notice           string         `json:"notice,omitempty"`
	Error            string         `json:"error,omitempty"`
}

func (a *App) runAll(meta auditMeta, plan []planned, remote, scriptBody string, timeout time.Duration, allowOutflow bool, parallel int, stdin io.Reader, warnings []string) error {
	if parallel > 1 {
		return a.runParallel(meta, plan, remote, scriptBody, timeout, allowOutflow, parallel, warnings)
	}
	var results []execResult
	final := 0
	for _, p := range plan {
		if p.dec.NeedsConfirm {
			if err := confirmAliasWithin(p.host.Alias, a.Yes, timeout); err != nil {
				a.logDenial(meta, p.host, &p.dec, err.Error())
				return err
			}
		}
		suppress, needsOut := guard.ExecOutflow(p.eff.NoDataOut, allowOutflow)
		if needsOut {
			if err := confirmOutflowWithin(a.Yes, timeout); err != nil {
				a.logDenial(meta, p.host, &p.dec, err.Error())
				return err
			}
		}
		a.header(p.host)
		res := execResult{Host: p.host.Alias, Group: p.host.Group, Env: p.host.EnvName}
		outCap := &capWriter{max: 4 << 10}
		errCap := &capWriter{max: 4 << 10}
		var stdout, stderr io.Writer
		var outBuf, errBuf bytes.Buffer
		if suppress {
			stdout = io.Discard
			stderr = io.Discard
			res.StdoutSuppressed = true
			res.Notice = guard.OutflowDiscarded
			fmt.Fprintln(a.Err, guard.OutflowDiscarded)
		} else if a.JSON {
			stdout = io.MultiWriter(&outBuf, outCap)
			stderr = io.MultiWriter(&errBuf, errCap)
		} else {
			stdout = io.MultiWriter(a.Out, outCap)
			stderr = io.MultiWriter(a.Err, errCap)
		}
		outLimit := &outputLimiter{dst: stdout, maxLine: a.MaxLineBytes, maxTotal: a.MaxOutputBytes}
		errLimit := &outputLimiter{dst: stderr, maxLine: a.MaxLineBytes, maxTotal: a.MaxOutputBytes}
		start := time.Now()
		code, runErr := a.runExecOutput(p, remote, scriptBody, outLimit, errLimit, stdin, timeout, &res.Connection, suppress)
		res.Truncated = outLimit.cut || errLimit.cut
		res.OmittedBytes = outLimit.omittedBytes + errLimit.omittedBytes
		if res.Truncated && !a.JSON {
			fmt.Fprintf(a.Err, "warning: output truncated, omitted %d bytes; remote command was drained, not replayed\n", res.OmittedBytes)
		}
		hostMeta := meta
		hostMeta.started = start
		if runErr != nil {
			res.Error = runErr.Error()
			res.ExitCode = exitcode.From(runErr)
			fmt.Fprintf(a.Err, "error: %s: %s\n", p.host.Alias, runErr.Error())
		} else {
			res.ExitCode = code
		}
		if a.JSON {
			res.Stdout, res.Stderr = outBuf.String(), errBuf.String()
		}
		st, exitCode := statusOf(res.ExitCode, runErr)
		res.Status, res.Outcome = st, executionOutcome(runErr)
		if res.Connection.Outcome != "" {
			res.Outcome = res.Connection.Outcome
		}
		if runErr != nil {
			hint := errorGuidance(res.ExitCode, runErr.Error())
			res.Guidance = &hint
		}
		extra := ""
		if runErr != nil {
			extra = runErr.Error()
		}
		summary := summarizeOutputs(outCap.buf.String(), errCap.buf.String(), outCap.cut || errCap.cut || res.Truncated, extra)
		if suppress {
			summary = guard.OutflowDiscarded
			if extra != "" {
				summary = guard.OutflowDiscarded + "; " + extra
			}
		}
		if err := a.logRemote(hostMeta, p.host, p.dec, st, exitCode, summary, ""); err != nil {
			return err
		}
		results = append(results, res)
		final = preferCode(final, res.ExitCode)
	}
	if a.JSON {
		body := map[string]any{"results": results}
		if len(warnings) > 0 {
			body["warnings"] = warnings
		}
		if err := a.emit(body); err != nil {
			return err
		}
	}
	if final != 0 {
		return exitcode.Silent(final)
	}
	return nil
}

func (a *App) confirmAll(meta auditMeta, plan []planned, allowOutflow bool, timeout time.Duration) error {
	askedOut := false
	for _, p := range plan {
		if p.dec.NeedsConfirm {
			if err := confirmAliasWithin(p.host.Alias, a.Yes, timeout); err != nil {
				a.logDenial(meta, p.host, &p.dec, err.Error())
				return err
			}
		}
		if _, needs := guard.ExecOutflow(p.eff.NoDataOut, allowOutflow); needs && !askedOut {
			if err := confirmOutflowWithin(a.Yes, timeout); err != nil {
				a.logDenial(meta, p.host, &p.dec, err.Error())
				return err
			}
			askedOut = true
		}
	}
	return nil
}

func (a *App) runParallel(meta auditMeta, plan []planned, remote, scriptBody string, timeout time.Duration, allowOutflow bool, parallel int, warnings []string) error {
	if err := a.confirmAll(meta, plan, allowOutflow, timeout); err != nil {
		return err
	}
	results := make([]execResult, len(plan))
	var mu sync.Mutex
	var auditErr error
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, p := range plan {
		wg.Add(1)
		go func(i int, p planned) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, auditFailure := a.execCaptured(meta, p, remote, scriptBody, timeout, allowOutflow, &mu)
			mu.Lock()
			results[i] = res
			if auditFailure != nil && auditErr == nil {
				auditErr = auditFailure
			}
			mu.Unlock()
		}(i, p)
	}
	wg.Wait()
	if auditErr != nil {
		return auditErr
	}
	if a.JSON {
		body := map[string]any{"results": results}
		if len(warnings) > 0 {
			body["warnings"] = warnings
		}
		if err := a.emit(body); err != nil {
			return err
		}
	}
	final := 0
	for _, res := range results {
		final = preferCode(final, res.ExitCode)
	}
	if final != 0 {
		return exitcode.Silent(final)
	}
	return nil
}

func (a *App) execCaptured(meta auditMeta, p planned, remote, scriptBody string, timeout time.Duration, allowOutflow bool, printMu *sync.Mutex) (execResult, error) {
	suppress, _ := guard.ExecOutflow(p.eff.NoDataOut, allowOutflow)
	res := execResult{Host: p.host.Alias, Group: p.host.Group, Env: p.host.EnvName}
	outCap := &capWriter{max: 4 << 10}
	errCap := &capWriter{max: 4 << 10}
	var stdout, stderr io.Writer
	var outBuf, errBuf bytes.Buffer
	if suppress {
		stdout = io.Discard
		stderr = io.Discard
		res.StdoutSuppressed = true
		res.Notice = guard.OutflowDiscarded
	} else {
		stdout = io.MultiWriter(&outBuf, outCap)
		stderr = io.MultiWriter(&errBuf, errCap)
	}
	outLimit := &outputLimiter{dst: stdout, maxLine: a.MaxLineBytes, maxTotal: a.MaxOutputBytes}
	errLimit := &outputLimiter{dst: stderr, maxLine: a.MaxLineBytes, maxTotal: a.MaxOutputBytes}
	start := time.Now()
	code, runErr := a.runExecOutput(p, remote, scriptBody, outLimit, errLimit, nil, timeout, &res.Connection, suppress)
	res.Truncated = outLimit.cut || errLimit.cut
	res.OmittedBytes = outLimit.omittedBytes + errLimit.omittedBytes
	if res.Truncated && !a.JSON {
		fmt.Fprintf(a.Err, "warning: output truncated, omitted %d bytes; remote command was drained, not replayed\n", res.OmittedBytes)
	}
	hostMeta := meta
	hostMeta.started = start
	if runErr != nil {
		res.Error = runErr.Error()
		res.ExitCode = exitcode.From(runErr)
	} else {
		res.ExitCode = code
	}
	if a.JSON {
		res.Stdout, res.Stderr = outBuf.String(), errBuf.String()
	}
	printMu.Lock()
	a.header(p.host)
	if suppress {
		fmt.Fprintln(a.Err, guard.OutflowDiscarded)
	} else if !a.JSON {
		_, _ = a.Out.Write(outBuf.Bytes())
		_, _ = a.Err.Write(errBuf.Bytes())
	}
	if runErr != nil {
		fmt.Fprintf(a.Err, "error: %s: %s\n", p.host.Alias, runErr.Error())
	}
	printMu.Unlock()
	st, exitCode := statusOf(res.ExitCode, runErr)
	res.Status, res.Outcome = st, executionOutcome(runErr)
	if res.Connection.Outcome != "" {
		res.Outcome = res.Connection.Outcome
	}
	if runErr != nil {
		hint := errorGuidance(res.ExitCode, runErr.Error())
		res.Guidance = &hint
	}
	extra := ""
	if runErr != nil {
		extra = runErr.Error()
	}
	summary := summarizeOutputs(outCap.buf.String(), errCap.buf.String(), outCap.cut || errCap.cut || res.Truncated, extra)
	if suppress {
		summary = guard.OutflowDiscarded
		if extra != "" {
			summary = guard.OutflowDiscarded + "; " + extra
		}
	}
	if err := a.logRemote(hostMeta, p.host, p.dec, st, exitCode, summary, ""); err != nil {
		return res, err
	}
	return res, nil
}

// A transport failure cannot prove that a command never reached the host.
// Even a completed nonzero command may have produced side effects.
func executionOutcome(err error) string {
	if err != nil {
		return "unknown"
	}
	return "completed"
}

func (a *App) runExecOutput(p planned, remote, scriptBody string, out, errout *outputLimiter, stdin io.Reader, timeout time.Duration, info *connectionInfo, suppress bool) (int, error) {
	var stdout, stderr io.Writer = out, errout
	var outRedact, errRedact *execRedactor
	if a.AgentProfile && !a.UseDaemon && !suppress {
		outRedact, errRedact = &execRedactor{dst: out}, &execRedactor{dst: errout}
		stdout, stderr = outRedact, errRedact
	}
	code, err := a.runOneObserved(p, remote, scriptBody, stdout, stderr, stdin, timeout, info)
	if outRedact != nil {
		out.recordOmission(outRedact.finish())
		errout.recordOmission(errRedact.finish())
	}
	_ = out.Flush()
	_ = errout.Flush()
	return code, err
}

func (a *App) runOne(p planned, remote, scriptBody string, stdout, stderr io.Writer, stdin io.Reader, timeout time.Duration) (int, error) {
	return a.runOneObserved(p, remote, scriptBody, stdout, stderr, stdin, timeout, &connectionInfo{})
}

func (a *App) runOneObserved(p planned, remote, scriptBody string, stdout, stderr io.Writer, stdin io.Reader, timeout time.Duration, info *connectionInfo) (int, error) {
	info.Mode, info.Outcome = "direct", "not_started"
	if a.OperationContext != nil {
		if err := a.OperationContext.Err(); err != nil {
			return 0, err
		}
	}
	if a.UseDaemon {
		if scriptBody != "" {
			return 0, exitcode.New(exitcode.Usage, "--daemon accepts literal exec commands, not --stdin/--script")
		}
		return a.runViaDaemonObserved(p, remote, stdout, stderr, timeout, info, a.AgentProfile)
	}
	started := time.Now()
	client, err := a.dial(p.host, timeout)
	info.ConnectMS = time.Since(started).Milliseconds()
	if err != nil {
		return 0, err
	}
	defer client.Close()
	info.Connected = true
	ctx := context.Background()
	if a.OperationContext != nil {
		ctx = a.OperationContext
	}
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
		stop := context.AfterFunc(ctx, func() { _ = client.Close() })
		defer stop()
	}
	if scriptBody != "" {
		stdin = strings.NewReader(scriptBody)
	}
	started = time.Now()
	code, err := client.Run(ctx, remote, stdout, stderr, stdin)
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("command timed out; remote command did not report completion: %w", ctx.Err())
	}
	info.ExecutionMS, info.Outcome = time.Since(started).Milliseconds(), executionOutcome(err)
	if err != nil {
		return 0, sshWrapRun(err)
	}
	return code, nil
}

func sshWrapRun(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "timed out") {
		return exitcode.New(exitcode.Connect, "%s", err.Error())
	}
	return exitcode.New(exitcode.Connect, "%s", err.Error())
}

// agentScriptBody accepts either a raw remote script or, in agent mode, a
// JSON object whose script field is that script. Implicit agent stdin must
// not be a JSON object without that field, or a payload would be executed.
func agentScriptBody(raw string, agent, implicit bool) (string, error) {
	if !agent {
		if strings.TrimSpace(raw) == "" {
			return "", exitcode.New(exitcode.Usage, "empty command")
		}
		return raw, nil
	}
	trim := strings.TrimSpace(raw)
	if strings.HasPrefix(trim, "{") {
		var req struct {
			Script *string `json:"script"`
		}
		if json.Unmarshal([]byte(trim), &req) == nil && req.Script != nil {
			if strings.TrimSpace(*req.Script) == "" {
				return "", exitcode.New(exitcode.Usage, "script field must be a non-empty string")
			}
			return *req.Script, nil
		}
		if implicit && json.Valid([]byte(trim)) {
			var obj map[string]json.RawMessage
			if json.Unmarshal([]byte(trim), &obj) == nil {
				return "", exitcode.New(exitcode.Usage, "agent stdin JSON needs a script field")
			}
		}
	}
	if strings.TrimSpace(raw) == "" {
		return "", exitcode.New(exitcode.Usage, "agent mode with no command reads the remote script from stdin; pipe the script or {\"script\":\"...\"} so the local shell does not parse |, $0 or braces")
	}
	return raw, nil
}

func parseTimeout(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" {
		return 0, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return 0, fmt.Errorf("timeout must be non-negative")
		}
		return d, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid timeout %q", s)
	}
	return time.Duration(n) * time.Second, nil
}
