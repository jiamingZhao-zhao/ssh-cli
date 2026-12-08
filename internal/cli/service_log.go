package cli

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/audit"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/guard"
)

const serviceLogFileCap = 8
const servicePIDCap = 8

type serviceLogRequest struct {
	name          string
	port          int
	lines         int
	start, end    time.Time
	offset        string
	grep, pattern string
	redact        bool
	timeout       time.Duration
}

type serviceProcess struct {
	Port      int    `json:"port,omitempty"`
	PID       int    `json:"pid"`
	Name      string `json:"name,omitempty"`
	State     string `json:"state,omitempty"`
	Elapsed   string `json:"elapsed,omitempty"`
	Command   string `json:"command,omitempty"`
	Listening bool   `json:"listening"`
}

type logHolder struct {
	PID     int    `json:"pid"`
	Name    string `json:"name,omitempty"`
	Service string `json:"service,omitempty"`
}

type logSource struct {
	Path         string           `json:"path"`
	Registered   bool             `json:"registered"`
	Open         bool             `json:"open"`
	Shared       bool             `json:"shared"`
	Holders      []logHolder      `json:"holders,omitempty"`
	Coverage     *logCoverage     `json:"coverage,omitempty"`
	Matches      int              `json:"matches"`
	Truncated    bool             `json:"truncated"`
	OmittedBytes int              `json:"omittedBytes,omitempty"`
	Exceptions   []exceptionGroup `json:"exceptions,omitempty"`
	Error        string           `json:"error,omitempty"`
}

type serviceReport struct {
	Host               string           `json:"host"`
	Group              string           `json:"group"`
	Env                string           `json:"env"`
	Service            string           `json:"service"`
	Registered         bool             `json:"registered"`
	Port               int              `json:"port,omitempty"`
	Processes          []serviceProcess `json:"processes,omitempty"`
	Sources            []logSource      `json:"sources"`
	Coverage           *logCoverage     `json:"coverage,omitempty"`
	Matches            int              `json:"matches"`
	Truncated          bool             `json:"truncated"`
	Exceptions         []exceptionGroup `json:"exceptions,omitempty"`
	Summary            string           `json:"summary,omitempty"`
	Error              string           `json:"error,omitempty"`
	DiscoveryTruncated bool             `json:"discoveryTruncated,omitempty"`
	Discovery          string           `json:"discovery,omitempty"`
	exitCode           int
}

func (a *App) collectServiceLogs(req serviceLogRequest) error {
	req.name = strings.TrimSpace(req.name)
	if !config.ValidName(req.name) {
		return exitcode.New(exitcode.Usage, "invalid service name %q", req.name)
	}
	if req.port < 0 || req.port > 65535 {
		return exitcode.New(exitcode.Usage, "--port must be 0..65535")
	}
	if req.lines < 1 || req.lines > 5000 {
		return exitcode.New(exitcode.Usage, "--lines must be 1..5000")
	}
	if req.grep != "" && req.pattern != "" {
		return exitcode.New(exitcode.Usage, "specify at most one of --grep or --regex")
	}
	loc, err := logZone(req.offset)
	if err != nil {
		return err
	}
	if req.grep != "" {
		req.pattern = regexp.QuoteMeta(req.grep)
	}
	var filter *regexp.Regexp
	if req.pattern != "" {
		filter, err = regexp.Compile(req.pattern)
		if err != nil {
			return exitcode.New(exitcode.Usage, "invalid --regex: %s", err)
		}
	}
	cfg, hosts, err := a.loadSelection()
	if err != nil {
		return err
	}
	matched, skipped := selectServiceHosts(hosts, req.name, req.port)
	if len(matched) > guard.MaxBatchHosts {
		return exitcode.New(exitcode.Usage, "at most %d hosts", guard.MaxBatchHosts)
	}
	if len(matched) == 0 {
		return exitcode.New(exitcode.Usage, "no selected host has service %q; register it with host service set <alias> %s --port <listen> --log <path>, or pass --port to discover a listener", req.name, req.name)
	}
	a.Direct = true
	parent := a.OperationContext
	ctx := parent
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, req.timeout)
	defer cancel()
	a.OperationContext = ctx
	defer func() { a.OperationContext = parent }()
	reports := make([]serviceReport, 0, len(matched))
	final := exitcode.OK
	for _, host := range matched {
		report := a.inspectService(cfg, host, req, loc, filter)
		reports = append(reports, report)
		final = preferCode(final, report.exitCode)
	}
	if a.JSON {
		if err := a.emit(map[string]any{"service": req.name, "skipped": skipped, "results": reports}); err != nil {
			return err
		}
	} else {
		for _, report := range reports {
			fmt.Fprint(a.Out, report.text())
		}
		if len(skipped) > 0 {
			fmt.Fprintf(a.Err, "skipped hosts without service %s: %s\n", req.name, strings.Join(skipped, ", "))
		}
	}
	if final != exitcode.OK {
		return exitcode.Silent(final)
	}
	return nil
}

func (a *App) inspectService(cfg *config.Config, host config.ResolvedHost, req serviceLogRequest, loc *time.Location, filter *regexp.Regexp) serviceReport {
	report := serviceReport{Host: host.Alias, Group: host.Group, Env: host.EnvName, Service: req.name, Sources: []logSource{}}
	key, svc, registered := lookupService(host.Host, req.name)
	report.Registered = registered
	if key != "" {
		report.Service = key
	}
	port := req.port
	if port == 0 && svc != nil {
		port = svc.Port
	}
	report.Port = port
	names := serviceNames(host.Host, req.name)
	savedLine, savedTotal := a.MaxLineBytes, a.MaxOutputBytes
	defer func() {
		a.MaxLineBytes, a.MaxOutputBytes = savedLine, savedTotal
		a.logOutput = nil
	}()
	if a.MaxOutputBytes > 0 && a.MaxOutputBytes < 65536 {
		a.MaxOutputBytes = 65536
	}
	if a.MaxLineBytes > 0 && a.MaxLineBytes < 4096 {
		a.MaxLineBytes = 4096
	}
	listeners, truncated, discoverErr := a.discoverListeners(cfg, host, req.timeout)
	report.DiscoveryTruncated = truncated
	byPort := map[int][]serviceProcess{}
	for _, proc := range listeners {
		byPort[proc.Port] = append(byPort[proc.Port], proc)
	}
	if port > 0 {
		report.Processes = append([]serviceProcess(nil), byPort[port]...)
	}
	pids := pidsForServices(host.Host, req.name, port, byPort)
	procInfo := map[int]serviceProcess{}
	fdByPID := map[int][]string{}
	if len(pids) > 0 {
		info, files, more, err := a.discoverProcessFiles(cfg, host, pids, req.timeout)
		report.DiscoveryTruncated = report.DiscoveryTruncated || more
		if err != nil && discoverErr == nil {
			discoverErr = err
		}
		for pid, proc := range info {
			procInfo[pid] = proc
		}
		fdByPID = files
	}
	a.MaxLineBytes, a.MaxOutputBytes = savedLine, savedTotal
	for i := range report.Processes {
		if extra, ok := procInfo[report.Processes[i].PID]; ok {
			report.Processes[i].State = extra.State
			report.Processes[i].Elapsed = extra.Elapsed
			report.Processes[i].Command = extra.Command
		}
	}
	pidHolders := map[int]logHolder{}
	for _, name := range names {
		_, sibling, ok := lookupService(host.Host, name)
		siblingPort := 0
		if ok && sibling != nil {
			siblingPort = sibling.Port
		}
		if strings.EqualFold(name, req.name) && port > 0 {
			siblingPort = port
		}
		for _, proc := range byPort[siblingPort] {
			if _, seen := pidHolders[proc.PID]; !seen {
				pidHolders[proc.PID] = logHolder{PID: proc.PID, Name: proc.Name, Service: name}
			}
		}
	}
	report.Sources = sourcesForService(svc, report.Processes, fdByPID, pidHolders)
	if discoverErr != nil {
		report.Discovery = discoverErr.Error()
		if len(report.Sources) == 0 || exitcode.From(discoverErr) == exitcode.Denied {
			report.exitCode = exitcode.From(discoverErr)
			report.Error = discoverErr.Error()
			report.finish()
			return report
		}
	}
	a.logOutput = &logOutputOptions{
		redact: req.redact, filter: filter, zone: loc, summary: true,
		requestedSince: req.start, requestedUntil: req.end, serviceNames: names,
	}
	if !req.start.IsZero() || !req.end.IsZero() {
		a.logOutput.since, a.logOutput.until = req.start, req.end
	}
	commands := make([]string, 0, len(report.Sources))
	indexes := make([]int, 0, len(report.Sources))
	now := time.Now()
	for i := range report.Sources {
		command, err := logSnapshotCommand(report.Sources[i].Path, "", "", "", "", "", req.lines, now)
		if err != nil {
			report.Sources[i].Error = err.Error()
			continue
		}
		commands = append(commands, command)
		indexes = append(indexes, i)
	}
	if len(commands) > 0 {
		rows, err := a.runReadonly(cfg, host, commands, req.timeout)
		if err != nil {
			report.exitCode = exitcode.From(err)
			report.Error = err.Error()
			for _, index := range indexes[len(rows):] {
				report.Sources[index].Error = "log read was not started"
			}
		}
		for n, row := range rows {
			src := &report.Sources[indexes[n]]
			if row.Coverage != nil {
				cov := *row.Coverage
				src.Coverage = &cov
				src.Matches = cov.Matches
			}
			src.Truncated = row.Truncated
			src.OmittedBytes = row.OmittedBytes
			src.Exceptions = row.Exceptions
			for j := range src.Exceptions {
				src.Exceptions[j].Source = src.Path
				src.Exceptions[j].Shared = src.Shared
			}
			src.Error = commandFailure(row)
			report.exitCode = preferCode(report.exitCode, row.ExitCode)
		}
	}
	for _, src := range report.Sources {
		if src.Error != "" && report.exitCode == exitcode.OK {
			report.exitCode = exitcode.Connect
		}
	}
	report.finish()
	return report
}

func (r *serviceReport) finish() {
	r.Coverage = rollupCoverage(r.Sources)
	r.Matches = r.Coverage.Matches
	r.Truncated = r.Coverage.Truncated
	var groups []exceptionGroup
	for _, src := range r.Sources {
		groups = append(groups, src.Exceptions...)
	}
	sort.Slice(groups, func(i, j int) bool {
		if !groups[i].lastAt.Equal(groups[j].lastAt) {
			return groups[i].lastAt.After(groups[j].lastAt)
		}
		if groups[i].Root != groups[j].Root {
			return groups[i].Root < groups[j].Root
		}
		if groups[i].Owner != groups[j].Owner {
			return groups[i].Owner < groups[j].Owner
		}
		return groups[i].Source < groups[j].Source
	})
	r.Exceptions = groups
	r.Summary = r.text()
}

func (a *App) discoverListeners(cfg *config.Config, host config.ResolvedHost, timeout time.Duration) ([]serviceProcess, bool, error) {
	command := shellCommand([]string{"ss", "-lptn"})
	rows, err := a.runReadonly(cfg, host, []string{command}, timeout)
	if len(rows) == 0 {
		return nil, false, err
	}
	if err == nil && rows[0].ExitCode != exitcode.OK {
		err = exitcode.New(exitcode.Connect, "ss: %s", commandFailure(rows[0]))
	}
	return parseListeners(rows[0].Stdout), rows[0].Truncated, err
}

func (a *App) discoverProcessFiles(cfg *config.Config, host config.ResolvedHost, pids []int, timeout time.Duration) (map[int]serviceProcess, map[int][]string, bool, error) {
	commands := []string{processCommand(pids), fdCommand(pids)}
	rows, err := a.runReadonly(cfg, host, commands, timeout)
	info := map[int]serviceProcess{}
	files := map[int][]string{}
	truncated := false
	if len(rows) > 0 {
		info = parseProcessTable(rows[0].Stdout)
		truncated = rows[0].Truncated
	}
	if len(rows) > 1 {
		only := 0
		if len(pids) == 1 {
			only = pids[0]
		}
		files = parseFDListing(rows[1].Stdout, only)
		truncated = truncated || rows[1].Truncated
	}
	if err == nil {
		for i, row := range rows {
			if row.ExitCode != exitcode.OK {
				err = exitcode.New(exitcode.Connect, "%s: %s", commands[i], commandFailure(row))
				break
			}
		}
	}
	return info, files, truncated, err
}

func (a *App) runReadonly(cfg *config.Config, host config.ResolvedHost, commands []string, timeout time.Duration) ([]commandOutput, error) {
	meta := a.auditMeta(audit.OpExec, strings.Join(commands, "; "), "", "")
	planned, err := a.plan(cfg, []config.ResolvedHost{host}, meta, func(eff guard.Effective) guard.Decision {
		parts := make([]guard.Decision, 0, len(commands))
		for _, command := range commands {
			parts = append(parts, guard.DecideQuery(eff, command))
		}
		return guard.Merge(parts...)
	})
	if err != nil {
		return nil, err
	}
	if len(planned) != 1 {
		return nil, exitcode.New(exitcode.Denied, "host %s was not admitted", host.Alias)
	}
	p := planned[0]
	if err := a.confirmPlanned(meta, p); err != nil {
		return nil, err
	}
	started := time.Now()
	rows, runErr := a.runCommands(p, commands, timeout, a.logOutput == nil)
	// A failed dial has no command result. Record the attempt without
	// attributing it to a remote command that never started.
	auditRows := rows
	if len(rows) == 0 && runErr != nil {
		auditRows = []commandOutput{{Command: meta.command, ExitCode: exitcode.Connect, Error: runErr.Error()}}
	}
	// Process probes can contain unredacted argv. Audit the outcome only.
	if err := a.auditQueries(meta, p, started, auditRows, a.logOutput != nil); err != nil {
		return rows, err
	}
	return rows, runErr
}

func commandFailure(row commandOutput) string {
	if row.Error != "" || row.ExitCode == exitcode.OK {
		return row.Error
	}
	if msg := strings.TrimSpace(row.Stderr); msg != "" {
		return msg
	}
	return fmt.Sprintf("exit %d", row.ExitCode)
}

func selectServiceHosts(hosts []config.ResolvedHost, name string, port int) ([]config.ResolvedHost, []string) {
	var matched []config.ResolvedHost
	var skipped []string
	for _, host := range hosts {
		if _, _, ok := lookupService(host.Host, name); ok || port > 0 {
			matched = append(matched, host)
			continue
		}
		skipped = append(skipped, host.Alias)
	}
	return matched, skipped
}

func lookupService(host *config.Host, name string) (string, *config.Service, bool) {
	if host == nil {
		return "", nil, false
	}
	for key, svc := range host.Services {
		if strings.EqualFold(key, name) && svc != nil {
			return key, svc, true
		}
	}
	return "", nil, false
}

func serviceNames(host *config.Host, requested string) []string {
	names := []string{requested}
	if host == nil {
		return names
	}
	for name := range host.Services {
		if !strings.EqualFold(name, requested) {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	return names
}

func pidsForServices(host *config.Host, requested string, port int, byPort map[int][]serviceProcess) []int {
	seen := map[int]bool{}
	var pids []int
	add := func(port int) {
		for _, proc := range byPort[port] {
			if proc.PID <= 0 || seen[proc.PID] || len(pids) >= servicePIDCap {
				continue
			}
			seen[proc.PID] = true
			pids = append(pids, proc.PID)
		}
	}
	add(port)
	if host != nil {
		for name, svc := range host.Services {
			if svc == nil || strings.EqualFold(name, requested) {
				continue
			}
			add(svc.Port)
		}
	}
	return pids
}

func sourcesForService(svc *config.Service, processes []serviceProcess, fds map[int][]string, pidHolders map[int]logHolder) []logSource {
	holders := map[string][]logHolder{}
	for pid, paths := range fds {
		holder := pidHolders[pid]
		holder.PID = pid
		for _, p := range paths {
			holders[p] = append(holders[p], holder)
		}
	}
	discovered := map[string]bool{}
	for _, proc := range processes {
		for _, p := range fds[proc.PID] {
			if looksLikeLog(p) {
				discovered[p] = true
			}
		}
	}
	var ordered []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] || len(ordered) >= serviceLogFileCap {
			return
		}
		seen[p] = true
		ordered = append(ordered, p)
	}
	registeredSet := map[string]bool{}
	if svc != nil {
		for _, p := range svc.Logs {
			registeredSet[p] = true
			add(p)
		}
	}
	paths := make([]string, 0, len(discovered))
	for p := range discovered {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		add(p)
	}
	out := make([]logSource, 0, len(ordered))
	for _, p := range ordered {
		got := holders[p]
		sort.Slice(got, func(i, j int) bool { return got[i].PID < got[j].PID })
		out = append(out, logSource{Path: p, Registered: registeredSet[p], Open: len(got) > 0, Shared: len(got) > 1, Holders: got})
	}
	return out
}

var ssUser = regexp.MustCompile(`\(\("([^"]*)",pid=(\d+),fd=\d+\)`)

func parseListeners(text string) []serviceProcess {
	var out []serviceProcess
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "LISTEN" {
			continue
		}
		port := listenPort(fields)
		if port == 0 {
			continue
		}
		for _, match := range ssUser.FindAllStringSubmatch(line, -1) {
			pid, err := strconv.Atoi(match[2])
			if err != nil || pid <= 0 {
				continue
			}
			key := strconv.Itoa(port) + ":" + match[2]
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, serviceProcess{Port: port, PID: pid, Name: match[1], Listening: true})
		}
	}
	return out
}

func listenPort(fields []string) int {
	// ss -lptn columns: State Recv-Q Send-Q Local Peer ...
	if len(fields) < 5 {
		return 0
	}
	return trailingPort(fields[3])
}

func trailingPort(address string) int {
	if strings.HasPrefix(address, "[") {
		end := strings.LastIndex(address, "]:")
		if end < 0 {
			return 0
		}
		n, err := strconv.Atoi(address[end+2:])
		if err != nil || n < 1 || n > 65535 {
			return 0
		}
		return n
	}
	colon := strings.LastIndex(address, ":")
	if colon < 0 || colon == len(address)-1 {
		return 0
	}
	n, err := strconv.Atoi(address[colon+1:])
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

func parseProcessTable(text string) map[int]serviceProcess {
	out := map[int]serviceProcess{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		rest := strings.TrimSpace(line)
		for i := 0; i < 3; i++ {
			rest = strings.TrimSpace(rest)
			cut := strings.IndexAny(rest, " \t")
			if cut < 0 {
				rest = ""
				break
			}
			rest = strings.TrimSpace(rest[cut:])
		}
		out[pid] = serviceProcess{PID: pid, State: fields[1], Elapsed: fields[2], Command: rest}
	}
	return out
}

func parseFDListing(text string, pid int) map[int][]string {
	out := map[int][]string{}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "/proc/") && strings.Contains(trim, "/fd") {
			parts := strings.Split(trim, "/")
			if len(parts) >= 3 {
				if n, err := strconv.Atoi(parts[2]); err == nil {
					pid = n
				}
			}
			continue
		}
		arrow := strings.Index(line, " -> ")
		if arrow < 0 || pid <= 0 {
			continue
		}
		target := strings.TrimSpace(line[arrow+4:])
		target = strings.TrimSuffix(target, " (deleted)")
		if !usableFDTarget(target) {
			continue
		}
		key := strconv.Itoa(pid) + "\x00" + target
		if seen[key] {
			continue
		}
		seen[key] = true
		out[pid] = append(out[pid], target)
	}
	return out
}

func usableFDTarget(p string) bool {
	if p == "" || strings.HasPrefix(p, "socket:") || strings.HasPrefix(p, "pipe:") || strings.HasPrefix(p, "anon_inode:") {
		return false
	}
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "/dev/") && !strings.HasPrefix(p, "/proc/") && !strings.HasPrefix(p, "/sys/")
}

func looksLikeLog(p string) bool {
	if p == "" || strings.HasPrefix(p, "socket:") || strings.HasPrefix(p, "pipe:") || strings.HasPrefix(p, "anon_inode:") {
		return false
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "/dev/") || strings.HasPrefix(p, "/proc/") || strings.HasPrefix(p, "/sys/") {
		return false
	}
	low := strings.ToLower(p)
	if strings.HasSuffix(low, ".jar") || strings.HasSuffix(low, ".class") || strings.Contains(low, ".so") {
		return false
	}
	base := path.Base(low)
	return strings.Contains(low, "/log") || strings.HasSuffix(base, ".log") || strings.HasSuffix(base, ".out") || strings.HasSuffix(base, ".err") || strings.Contains(base, "stdout") || strings.Contains(base, "stderr") || strings.Contains(base, "error")
}

func processCommand(pids []int) string {
	parts := make([]string, len(pids))
	for i, pid := range pids {
		parts[i] = strconv.Itoa(pid)
	}
	return shellCommand([]string{"ps", "-p", strings.Join(parts, ","), "-o", "pid=,stat=,etime=,args="})
}

func fdCommand(pids []int) string {
	args := []string{"ls", "-l", "--"}
	for _, pid := range pids {
		args = append(args, "/proc/"+strconv.Itoa(pid)+"/fd")
	}
	return shellCommand(args)
}

func rollupCoverage(sources []logSource) *logCoverage {
	out := &logCoverage{CoversWindow: true, Note: scanNoteCovered}
	if len(sources) == 0 {
		out.CoversWindow = false
		out.Note = "no log source was read"
		return out
	}
	saw := false
	for _, src := range sources {
		out.Truncated = out.Truncated || src.Truncated
		if src.Coverage == nil || src.Error != "" {
			out.CoversWindow = false
			out.Note = "a log source was not read completely"
		}
		if src.Coverage == nil {
			continue
		}
		saw = true
		out.ScannedLines += src.Coverage.ScannedLines
		out.Matches += src.Coverage.Matches
		out.Truncated = out.Truncated || src.Coverage.Truncated
		out.OmittedGroups += src.Coverage.OmittedGroups
		if !src.Coverage.CoversWindow {
			out.CoversWindow = false
			if src.Error == "" && out.Note == scanNoteCovered {
				out.Note = src.Coverage.Note
			}
		}
		if src.Coverage.EarliestScanned != "" && (out.EarliestScanned == "" || src.Coverage.EarliestScanned < out.EarliestScanned) {
			out.EarliestScanned = src.Coverage.EarliestScanned
		}
		if src.Coverage.LatestScanned > out.LatestScanned {
			out.LatestScanned = src.Coverage.LatestScanned
		}
		if out.RequestedSince == "" {
			out.RequestedSince = src.Coverage.RequestedSince
			out.RequestedUntil = src.Coverage.RequestedUntil
		}
	}
	if out.CoversWindow && out.RequestedSince == "" && out.RequestedUntil == "" {
		out.Note = scanNoteOpen
	}
	if !saw {
		out.CoversWindow = false
		if out.Note == scanNoteCovered {
			out.Note = "no log source was read"
		}
	}
	return out
}

func (r serviceReport) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "service: %s host=%s env=%s registered=%t port=%d\n", r.Service, r.Host, r.Env, r.Registered, r.Port)
	if len(r.Processes) == 0 {
		fmt.Fprintf(&b, "process: not listening\n")
	}
	for _, proc := range r.Processes {
		fmt.Fprintf(&b, "process: pid=%d name=%s state=%s elapsed=%s listening=%t\n", proc.PID, emptyAsNone(proc.Name), emptyAsNone(proc.State), emptyAsNone(proc.Elapsed), proc.Listening)
		if proc.Command != "" {
			fmt.Fprintf(&b, "  %s\n", proc.Command)
		}
	}
	if len(r.Sources) == 0 {
		fmt.Fprintf(&b, "source: none\n")
	}
	for _, src := range r.Sources {
		fmt.Fprintf(&b, "source: %s registered=%t open=%t shared=%t\n", src.Path, src.Registered, src.Open, src.Shared)
		if len(src.Holders) > 0 {
			parts := make([]string, len(src.Holders))
			for i, holder := range src.Holders {
				label := holder.Service
				if label == "" {
					label = holder.Name
				}
				parts[i] = fmt.Sprintf("pid %d %s", holder.PID, emptyAsNone(label))
			}
			fmt.Fprintf(&b, "  holders: %s\n", strings.Join(parts, ", "))
		}
		if src.Error != "" {
			fmt.Fprintf(&b, "  error: %s\n", src.Error)
		}
	}
	cov := r.Coverage
	if cov == nil {
		cov = &logCoverage{Note: "no log source was read"}
	}
	fmt.Fprintf(&b, "coverage: requested %s; earliest %s; latest %s; scanned %d; covers=%t; %s\n",
		requestedWindow(*cov), emptyAsNone(cov.EarliestScanned), emptyAsNone(cov.LatestScanned), cov.ScannedLines, cov.CoversWindow, cov.Note)
	fmt.Fprintf(&b, "matches: %d\ntruncated: %t\n", cov.Matches, cov.Truncated)
	if r.Discovery != "" {
		fmt.Fprintf(&b, "discovery: %s\n", r.Discovery)
	} else if r.DiscoveryTruncated {
		fmt.Fprintf(&b, "discovery: output truncated; a listener or log file may be missing\n")
	}
	if len(r.Exceptions) == 0 {
		fmt.Fprintf(&b, "exceptions: 0\n")
	} else {
		fmt.Fprintf(&b, "exceptions: %d groups, newest first\n", len(r.Exceptions))
		for _, group := range r.Exceptions {
			extra := ""
			if group.TraceID != "" {
				extra += " trace=" + group.TraceID
			}
			if group.Owner != "" {
				extra += " owner=" + group.Owner
			}
			if group.Source != "" {
				extra += " source=" + group.Source
			}
			if group.Shared {
				extra += " shared"
			}
			fmt.Fprintf(&b, "%dx %s .. %s%s\n  %s\n", group.Count, emptyAsNone(group.First), emptyAsNone(group.Last), extra, group.Root)
		}
	}
	if cov.OmittedGroups > 0 {
		fmt.Fprintf(&b, "%d older groups omitted\n", cov.OmittedGroups)
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "error: %s\n", r.Error)
	}
	return b.String()
}

func logZone(offset string) (*time.Location, error) {
	if offset == "" {
		offset = "+00:00"
	}
	zone, err := time.Parse("-07:00", offset)
	if err != nil || len(offset) != 6 || zone.Format("-07:00") != offset && offset != "-00:00" {
		return nil, exitcode.New(exitcode.Usage, "--file-offset must be a UTC offset such as +08:00")
	}
	_, seconds := zone.Zone()
	return time.FixedZone(offset, seconds), nil
}
