package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/catalog"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/exitcode"
)

func (a *App) hostCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Manage hosts",
	}
	cmd.AddCommand(a.hostAdd(), a.hostList(), a.hostRemove(), a.hostEdit(), a.hostMetadata(), a.hostService())
	return cmd
}

type hostFlags struct {
	group    string
	address  string
	port     int
	user     string
	identity string
	pwStdin  bool
	agentKey string
	agent    bool
	policy   string
	tags     []string
	via      string
	def      bool
	clearTag bool
	clearVia bool
}

func bindHostFlags(cmd *cobra.Command, f *hostFlags, add bool) {
	req := ""
	if add {
		req = " (required)"
	}
	cmd.Flags().StringVar(&f.group, "group", "", "group the host belongs to"+req)
	cmd.Flags().StringVar(&f.address, "host", "", "address or DNS name"+req)
	cmd.Flags().IntVar(&f.port, "port", 0, "port (default 22)")
	cmd.Flags().StringVar(&f.user, "user", "", "login user"+req)
	cmd.Flags().StringVar(&f.identity, "identity", "", "private key path (unencrypted)")
	cmd.Flags().BoolVar(&f.pwStdin, "password-stdin", false, "read the password from stdin")
	cmd.Flags().BoolVar(&f.agent, "agent", false, "authenticate using local SSH_AUTH_SOCK (no forwarding)")
	cmd.Flags().StringVar(&f.agentKey, "agent-key", "", "select one ssh-agent SHA256 fingerprint; empty clears selection on edit")
	cmd.Flags().StringVar(&f.policy, "policy", "", "named policy")
	cmd.Flags().StringArrayVar(&f.tags, "tag", nil, "tag (repeatable; replaces tags on edit)")
	cmd.Flags().StringVar(&f.via, "via", "", "already registered jump host; the shell still runs on this host")
	cmd.Flags().BoolVar(&f.def, "set-default", false, "make this the default host")
	if !add {
		cmd.Flags().BoolVar(&f.clearTag, "clear-tags", false, "remove all tags")
		cmd.Flags().BoolVar(&f.clearVia, "clear-via", false, "connect directly, without a jump host")
	}
}

func (a *App) hostAdd() *cobra.Command {
	var f hostFlags
	cmd := &cobra.Command{
		Use:   "add <alias>",
		Short: "Add one host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			alias := args[0]
			if f.agent && (f.pwStdin || f.identity != "") {
				return exitcode.New(exitcode.Usage, "--agent cannot be combined with --identity or --password-stdin")
			}
			if f.agentKey != "" && !f.agent {
				return exitcode.New(exitcode.Usage, "--agent-key requires --agent")
			}
			if f.group == "" || f.address == "" || f.user == "" {
				return exitcode.New(exitcode.Usage, "--group, --host, and --user are required")
			}
			if f.identity != "" && f.pwStdin {
				return exitcode.New(exitcode.Usage, "pass only one of --identity and --password-stdin")
			}
			if err := checkPort(f.port); err != nil {
				return err
			}
			draft := catalog.HostDraft{
				Alias:      alias,
				Group:      f.group,
				Address:    f.address,
				User:       f.user,
				Identity:   f.identity,
				Agent:      f.agent,
				AgentKey:   f.agentKey,
				Policy:     f.policy,
				Tags:       splitList(f.tags),
				Via:        strings.TrimSpace(f.via),
				SetDefault: f.def,
			}
			if f.port != 0 {
				p := f.port
				draft.Port = &p
			}
			if f.identity == "" && !f.agent {
				pw, err := readPassword(a.In, a.Err, f.pwStdin)
				if err != nil {
					return err
				}
				draft.Password = pw
			}
			return catalogErr(catalog.AddHost(a.Dir, draft, catalog.Options{Warn: a.Err}))
		},
	}
	bindHostFlags(cmd, &f, true)
	return cmd
}

func (a *App) hostList() *cobra.Command {
	var search, ip string
	var roles, entries []string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List hosts (secrets are never shown)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(a.Dir)
			if err != nil {
				return exitcode.New(exitcode.Usage, "%s", err.Error())
			}
			index := cfg.Index()
			aliases := make([]string, 0, len(index))
			for alias := range index {
				aliases = append(aliases, alias)
			}
			sort.Strings(aliases)
			if a.Env != "" {
				filtered := aliases[:0]
				for _, alias := range aliases {
					if index[alias].EnvName == a.Env {
						filtered = append(filtered, alias)
					}
				}
				aliases = filtered
			}
			filtered := aliases[:0]
			for _, alias := range aliases {
				h := index[alias]
				if len(a.Hosts) > 0 && !containsText(a.Hosts, alias) || len(a.Groups) > 0 && !containsText(a.Groups, h.Group) || len(a.Tags) > 0 && !overlapText(a.Tags, h.Host.Tags) {
					continue
				}
				if len(roles) > 0 && !overlapText(splitList(roles), h.Host.Roles) || len(entries) > 0 && !overlapText(splitList(entries), h.Host.Entrypoints) {
					continue
				}
				if ip != "" && ip != h.Host.Host && ip != h.Host.LANIP && ip != h.Host.PublicIP {
					continue
				}
				names := make([]string, 0, len(h.Host.Services))
				for name := range h.Host.Services {
					names = append(names, name)
				}
				text := strings.Join(append([]string{alias, h.Group, h.EnvName, h.Host.Host, h.Host.LANIP, h.Host.PublicIP}, append(append(append(append([]string{}, h.Host.Tags...), h.Host.Roles...), h.Host.Entrypoints...), names...)...), " ")
				if search != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(search)) {
					continue
				}
				filtered = append(filtered, alias)
			}
			aliases = filtered
			type view struct {
				Alias       string                     `json:"alias"`
				Group       string                     `json:"group"`
				Env         string                     `json:"env"`
				Host        string                     `json:"host"`
				Port        int                        `json:"port"`
				User        string                     `json:"user"`
				Auth        string                     `json:"auth"`
				AgentKey    string                     `json:"agentKey,omitempty"`
				Via         string                     `json:"via,omitempty"`
				Tags        []string                   `json:"tags,omitempty"`
				Policy      string                     `json:"policy,omitempty"`
				PasswordRef string                     `json:"passwordRef,omitempty"`
				LANIP       string                     `json:"lanIp,omitempty"`
				PublicIP    string                     `json:"publicIp,omitempty"`
				Roles       []string                   `json:"roles,omitempty"`
				Entrypoints []string                   `json:"entrypoints,omitempty"`
				Services    map[string]*config.Service `json:"services,omitempty"`
			}
			views := make([]view, 0, len(aliases))
			for _, alias := range aliases {
				h := index[alias]
				views = append(views, view{
					Alias: alias, Group: h.Group, Env: h.EnvName,
					Host: h.Host.Host, Port: h.Host.PortOrDefault(), User: h.Host.User,
					AgentKey: h.Host.AgentKey, Auth: authLabel(h.Host), Via: strings.TrimSpace(h.Host.Via),
					Tags: h.Host.Tags, Policy: h.Host.Policy,
					PasswordRef: h.Host.PasswordRef, LANIP: h.Host.LANIP, PublicIP: h.Host.PublicIP, Roles: h.Host.Roles, Entrypoints: h.Host.Entrypoints, Services: h.Host.Services,
				})
			}
			if a.JSON {
				return a.emit(map[string]any{"hosts": views})
			}
			rows := make([][]string, len(views))
			for i, v := range views {
				via := v.Via
				if via == "" {
					via = "-"
				}
				rows[i] = []string{v.Alias, v.Group, v.Env, v.Host, fmt.Sprintf("%d", v.Port), v.User, v.Auth, via, strings.Join(v.Tags, ",")}
			}
			a.table([]string{"ALIAS", "GROUP", "ENV", "HOST", "PORT", "USER", "AUTH", "VIA", "TAGS"}, rows)
			return nil
		},
	}
	cmd.Flags().StringVar(&search, "search", "", "case-insensitive search of aliases, addresses, groups, environments, tags, roles and entrypoints")
	cmd.Flags().StringVar(&ip, "ip", "", "exact primary, LAN or public address annotation (does not change SSH routing)")
	cmd.Flags().StringArrayVar(&roles, "role", nil, "filter role annotation (OR within roles; AND with other filters)")
	cmd.Flags().StringArrayVar(&entries, "entrypoint", nil, "filter served entrypoint annotation (OR within entries)")
	return cmd
}

func containsText(list []string, value string) bool {
	for _, s := range list {
		if s == value {
			return true
		}
	}
	return false
}
func overlapText(a, b []string) bool {
	for _, s := range a {
		if containsText(b, s) {
			return true
		}
	}
	return false
}

func (a *App) hostRemove() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <alias>",
		Short: "Remove one host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return catalogErr(catalog.RemoveHost(a.Dir, args[0], catalog.Options{Warn: a.Err}))
		},
	}
}

func (a *App) hostEdit() *cobra.Command {
	var f hostFlags
	cmd := &cobra.Command{
		Use:   "edit <alias>",
		Short: "Edit one host without rewriting the others",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			alias := args[0]
			draft := catalog.HostDraft{Alias: alias}
			if cmd.Flags().Changed("agent-key") {
				draft.AgentKey, draft.HasAgentKey = f.agentKey, true
			}
			if cmd.Flags().Changed("agent") {
				if !f.agent || f.pwStdin || cmd.Flags().Changed("identity") {
					return exitcode.New(exitcode.Usage, "use --agent alone, or --identity/--password-stdin to change auth")
				}
				draft.Agent, draft.HasAgent = true, true
			}
			if cmd.Flags().Changed("group") {
				draft.HasGroup = true
				draft.Group = f.group
			}
			if cmd.Flags().Changed("host") {
				draft.HasAddress = true
				draft.Address = f.address
			}
			if cmd.Flags().Changed("port") {
				draft.HasPort = true
				p := f.port
				draft.Port = &p
			}
			if cmd.Flags().Changed("user") {
				draft.HasUser = true
				draft.User = f.user
			}
			if cmd.Flags().Changed("policy") {
				draft.HasPolicy = true
				draft.Policy = f.policy
			}
			if cmd.Flags().Changed("tag") {
				draft.HasTags = true
				draft.Tags = splitList(f.tags)
			}
			if f.clearTag {
				draft.ClearTags = true
			}
			if f.def {
				draft.SetDefault = true
			}
			if f.clearTag && cmd.Flags().Changed("tag") {
				return exitcode.New(exitcode.Usage, "use only one of --tag and --clear-tags")
			}
			if f.clearVia && cmd.Flags().Changed("via") {
				return exitcode.New(exitcode.Usage, "use only one of --via and --clear-via")
			}
			if cmd.Flags().Changed("via") {
				draft.HasVia = true
				draft.Via = f.via
			}
			if f.clearVia {
				draft.ClearVia = true
			}
			if f.identity != "" && f.pwStdin {
				return exitcode.New(exitcode.Usage, "pass only one of --identity and --password-stdin")
			}
			if err := checkPort(f.port); err != nil {
				return err
			}
			if cmd.Flags().Changed("identity") {
				draft.HasIdentity = true
				draft.Identity = f.identity
			}
			if f.pwStdin {
				pw, err := readPassword(a.In, a.Err, true)
				if err != nil {
					return err
				}
				draft.HasPassword = true
				draft.Password = pw
			}
			return a.withConfirm(func(phrase string) error {
				return catalog.UpdateHost(a.Dir, draft, catalog.Options{Warn: a.Err, HumanConfirm: phrase})
			})
		},
	}
	bindHostFlags(cmd, &f, false)
	return cmd
}

func authLabel(h *config.Host) string {
	if h.Auth != "" {
		return h.Auth
	}
	if h.Identity != "" {
		return "key"
	}
	if h.PasswordRef != "" {
		return "password"
	}
	return "unset"
}

func checkPort(port int) error {
	if port < 0 || port > 65535 {
		return exitcode.New(exitcode.Usage, "invalid port %d", port)
	}
	return nil
}

func (a *App) table(headers []string, rows [][]string) {
	p := a.printer()
	p.Table(headers, rows)
}

func catalogErr(err error) error {
	if err == nil {
		return nil
	}
	return exitcode.New(exitcode.Usage, "%s", err.Error())
}
