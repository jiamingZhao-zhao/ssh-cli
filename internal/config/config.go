// Package config loads and stores hosts.yaml.
//
// A host belongs to exactly one group. The group carries exactly one env label,
// and the host inherits it — hosts cannot set env. Tags select hosts only.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/fsutil"
)

const (
	// FileName is the config document inside the config directory.
	FileName = "hosts.yaml"
	// KnownHostsName is the TOFU host key store.
	KnownHostsName = "known_hosts"
	// MaxViaHops is the longest jump chain, including the destination.
	// The first hop is dialed directly. Later hops are SSH handshakes
	// through the previous hop and never a shell on the jump host.
	MaxViaHops = 8
)

// nameRe matches aliases, group names, env names, and policy names.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// Mode is an ordered permission ceiling: readonly ⊂ standard ⊂ admin.
type Mode string

const (
	ModeUnset    Mode = ""
	ModeReadonly Mode = "readonly"
	ModeStandard Mode = "standard"
	ModeAdmin    Mode = "admin"
)

// Rank returns 1..3, or 0 when unset.
func (m Mode) Rank() int {
	switch m {
	case ModeReadonly:
		return 1
	case ModeStandard:
		return 2
	case ModeAdmin:
		return 3
	default:
		return 0
	}
}

// Valid reports whether m is a known mode. Unset is not valid for maxMode.
func (m Mode) Valid() bool {
	return m == ModeReadonly || m == ModeStandard || m == ModeAdmin
}

// Stricter returns the tighter of a and b. An unset mode does not constrain.
func Stricter(a, b Mode) Mode {
	ar, br := a.Rank(), b.Rank()
	if ar == 0 {
		return b
	}
	if br == 0 {
		return a
	}
	if ar < br {
		return a
	}
	return b
}

// UnmarshalYAML accepts only the three mode names.
func (m *Mode) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("mode must be a string")
	}
	got := Mode(value.Value)
	if got != ModeUnset && !got.Valid() {
		return fmt.Errorf("invalid mode %q (want readonly, standard, or admin)", value.Value)
	}
	*m = got
	return nil
}

// RelayMode is how relay is allowed. Iteration 1 only stores and displays it.
type RelayMode string

const (
	RelayUnset      RelayMode = ""
	RelayAllow      RelayMode = "allow"
	RelayDeny       RelayMode = "deny"
	RelaySourceOnly RelayMode = "source-only"
)

// UnmarshalYAML accepts source-only and bool-like true/false.
func (r *RelayMode) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("relay must be a string or bool")
	}
	switch value.Value {
	case "source-only":
		*r = RelaySourceOnly
	case "allow", "true":
		*r = RelayAllow
	case "deny", "false":
		*r = RelayDeny
	case "":
		*r = RelayUnset
	default:
		return fmt.Errorf("invalid relay %q", value.Value)
	}
	return nil
}

// Capabilities are ability switches. Nil pointers mean "not set at this layer".
type Capabilities struct {
	Upload   *bool     `yaml:"upload,omitempty"`
	Download *bool     `yaml:"download,omitempty"`
	Forward  *bool     `yaml:"forward,omitempty"`
	Relay    RelayMode `yaml:"relay,omitempty"`
	Service  *[]string `yaml:"service,omitempty"`
}

// Policy is a named allow/deny/confirm bundle.
type Policy struct {
	Mode           Mode          `yaml:"mode,omitempty"`
	Allow          *[]string     `yaml:"allow,omitempty"`
	Deny           []string      `yaml:"deny,omitempty"`
	Confirm        []string      `yaml:"confirm,omitempty"`
	Capabilities   *Capabilities `yaml:"capabilities,omitempty"`
	ProtectedPaths []string      `yaml:"protectedPaths,omitempty"`
}

// BreakGlass explicitly enables a human-confirmed single-command elevation.
type BreakGlass struct {
	Enabled bool   `yaml:"enabled,omitempty"`
	MaxTTL  string `yaml:"maxTtl,omitempty"`
}

// Env is a label definition. It is not a container; groups point at one env.
type Env struct {
	Label         string      `yaml:"label,omitempty"`
	Color         string      `yaml:"color,omitempty"`
	MaxMode       Mode        `yaml:"maxMode,omitempty"`
	DefaultPolicy string      `yaml:"defaultPolicy,omitempty"`
	BreakGlass    *BreakGlass `yaml:"breakGlass,omitempty"`
	NoDataOutflow bool        `yaml:"noDataOutflow,omitempty"`
}

// CleanLabel trims a display label. Empty is allowed. Newlines are rejected
// so list rows and connection banners stay on one line.
func CleanLabel(s string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, "\r\n") {
		return "", fmt.Errorf("label must be a single line")
	}
	return s, nil
}

// Group is the structural owner of hosts and of exactly one env label.
type Group struct {
	Env            string           `yaml:"env"`
	Label          string           `yaml:"label,omitempty"`
	Policy         string           `yaml:"policy,omitempty"`
	Allow          *[]string        `yaml:"allow,omitempty"`
	Deny           []string         `yaml:"deny,omitempty"`
	Confirm        []string         `yaml:"confirm,omitempty"`
	Capabilities   *Capabilities    `yaml:"capabilities,omitempty"`
	ProtectedPaths []string         `yaml:"protectedPaths,omitempty"`
	Hosts          map[string]*Host `yaml:"hosts,omitempty"`
}

// Host is connection info plus optional tighter policy. It has no env field.
type Host struct {
	LANIP       string   `yaml:"lanIp,omitempty" json:"lanIp,omitempty"`
	PublicIP    string   `yaml:"publicIp,omitempty" json:"publicIp,omitempty"`
	Roles       []string `yaml:"roles,omitempty" json:"roles,omitempty"`
	Entrypoints []string `yaml:"entrypoints,omitempty" json:"entrypoints,omitempty"`

	Host           string        `yaml:"host"`
	Port           int           `yaml:"port,omitempty"`
	User           string        `yaml:"user"`
	Auth           string        `yaml:"auth,omitempty"`
	PasswordRef    string        `yaml:"passwordRef,omitempty"`
	Identity       string        `yaml:"identity,omitempty"`
	AgentKey       string        `yaml:"agentKey,omitempty"`
	Tags           []string      `yaml:"tags,omitempty"`
	Policy         string        `yaml:"policy,omitempty"`
	Allow          *[]string     `yaml:"allow,omitempty"`
	Deny           []string      `yaml:"deny,omitempty"`
	Confirm        []string      `yaml:"confirm,omitempty"`
	Capabilities   *Capabilities `yaml:"capabilities,omitempty"`
	ProtectedPaths []string      `yaml:"protectedPaths,omitempty"`
	// Via is the alias of an already registered jump host.
	// Empty means a direct TCP connection. The interactive shell, exec,
	// SFTP, and metrics all run on this host; Via is transport only.
	Via string `yaml:"via,omitempty"`
	// Services names processes on this host for logs --service.
	// It does not change the SSH address, user, or policy.
	Services map[string]*Service `yaml:"services,omitempty" json:"services,omitempty"`
}

// Service is one named process. Port is its listen port. Logs are absolute
// paths already known to belong to it. Discovery can fill in a missing port
// or a log the process actually has open.
type Service struct {
	Port int      `yaml:"port,omitempty" json:"port,omitempty"`
	Logs []string `yaml:"logs,omitempty" json:"logs,omitempty"`
}

func validateServices(alias string, services map[string]*Service) error {
	if len(services) > 32 {
		return fmt.Errorf("host %q: at most 32 services", alias)
	}
	for name, svc := range services {
		if !ValidName(name) {
			return fmt.Errorf("host %q: invalid service name %q", alias, name)
		}
		if svc == nil {
			return fmt.Errorf("host %q: service %q is null", alias, name)
		}
		if svc.Port < 0 || svc.Port > 65535 {
			return fmt.Errorf("host %q: service %q: invalid port %d", alias, name, svc.Port)
		}
		if svc.Port == 0 && len(svc.Logs) == 0 {
			return fmt.Errorf("host %q: service %q needs a port or a log path", alias, name)
		}
		if len(svc.Logs) > 8 {
			return fmt.Errorf("host %q: service %q: at most 8 log paths", alias, name)
		}
		for _, p := range svc.Logs {
			if !validServiceLog(p) {
				return fmt.Errorf("host %q: service %q: log path must be an absolute path without shell syntax", alias, name)
			}
		}
	}
	return nil
}

func validServiceLog(p string) bool {
	if p == "" || len(p) > 512 || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\r\n'\"\\$;|&<>*?(){}[]`") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// PortOrDefault returns the TCP port, defaulting to 22.
func (h *Host) PortOrDefault() int {
	if h == nil || h.Port == 0 {
		return 22
	}
	return h.Port
}

// ConnFingerprint identifies this host's own connection fields.
// Address, port, user, auth, identity, passwordRef, and the via alias are
// included. Password bytes are not. Pooled sessions use SessionFingerprint,
// which also covers every resolved jump hop. The via alias alone does not.
func (h *Host) ConnFingerprint() string {
	if h == nil {
		return ""
	}
	auth := h.Auth
	if auth == "" {
		auth = "password"
	}
	canon := strings.Join([]string{
		strings.TrimSpace(h.Host),
		strconv.Itoa(h.PortOrDefault()),
		h.User,
		auth,
		h.Identity,
		h.PasswordRef,
		strings.TrimSpace(h.Via),
	}, "\x00")
	if h.AgentKey != "" {
		canon += "\x00agentKey\x00" + h.AgentKey
	}
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:])
}

// SessionFingerprint identifies the SSH route a pooled session is bound to.
// It hashes this host and every hop in the resolved jump chain: alias,
// address, port, user, auth mode, identity file, and passwordRef. Password
// bytes are not included. Editing a jump host without renaming its alias
// changes the fingerprint of every destination that reaches it. A chain that
// no longer resolves does not match a chain that did, so deleting a jump
// host drops those sessions.
func (c *Config) SessionFingerprint(h ResolvedHost) string {
	if h.Host == nil {
		return ""
	}
	var parts []string
	chain, err := c.ViaChainFrom(h)
	if err != nil || len(chain) == 0 {
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		parts = []string{"unresolved", h.Alias, msg, hopCanon(h.Alias, h.Host), strings.TrimSpace(h.Host.Via)}
	} else {
		parts = make([]string, len(chain))
		for i, hop := range chain {
			parts[i] = hopCanon(hop.Alias, hop.Host)
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func hopCanon(alias string, h *Host) string {
	if h == nil {
		return alias
	}
	auth := h.Auth
	if auth == "" {
		auth = "password"
	}
	canon := strings.Join([]string{
		alias,
		strings.TrimSpace(h.Host),
		strconv.Itoa(h.PortOrDefault()),
		h.User,
		auth,
		h.Identity,
		h.PasswordRef,
	}, "\x1f")
	if h.AgentKey != "" {
		canon += "\x1fagentKey\x1f" + h.AgentKey
	}
	return canon
}

// SessionDefaults is the in-process pool window. Empty fields use the built-in
// defaults: idle 5m, maxLife 60m. There is no background daemon.
type SessionDefaults struct {
	Idle    string `yaml:"idle,omitempty"`
	MaxLife string `yaml:"maxLife,omitempty"`
}

// Config is the on-disk document.
type Config struct {
	Audit    *AuditSettings     `yaml:"audit,omitempty"`
	Version  int                `yaml:"version"`
	Default  string             `yaml:"default,omitempty"`
	Policies map[string]*Policy `yaml:"policies,omitempty"`
	Envs     map[string]*Env    `yaml:"envs,omitempty"`
	Groups   map[string]*Group  `yaml:"groups,omitempty"`
	Tasks    map[string]any     `yaml:"tasks,omitempty"`
	Session  *SessionDefaults   `yaml:"session,omitempty"`
	// Dangerous is the opt-in dangerous-command catalog. Nil means the catalog
	// is present as a suggestion and is not enforced.
	Dangerous *DangerousCommands `yaml:"dangerousCommands,omitempty" json:"dangerousCommands,omitempty"`
	// PolicySigned is set once a master key has been used to write policy.mac.
	// Load then refuses a missing sidecar instead of treating the file as unsigned.
	PolicySigned bool `yaml:"policySigned,omitempty"`
}

// Zero retention disables automatic deletion. Integrity is explicitly enabled.
type AuditSettings struct {
	Integrity       bool `yaml:"integrity,omitempty" json:"integrity,omitempty"`
	RetentionDays   int  `yaml:"retentionDays,omitempty" json:"retentionDays,omitempty"`
	RequireWritable bool `yaml:"requireWritable,omitempty" json:"requireWritable,omitempty"`
}

// VerifyPolicy checks policy integrity after parse and prepare. The default
// accepts every config. cli and ui install an HMAC verifier. It must not call Load.
var VerifyPolicy = func(dir string, cfg *Config) error { return nil }

// BeforeSave runs after prepare and before hosts.yaml is written.
// policyhmac sets PolicySigned when a master key already exists.
var BeforeSave = func(dir string, cfg *Config) error { return nil }

// SignOnSave writes a policy integrity sidecar after a successful prepare.
// The default does nothing. A missing master key should skip signing.
var SignOnSave = func(dir string, cfg *Config) error { return nil }

// AfterSave runs after hosts.yaml and the policy sidecar are written.
// confirmgate records credential-to-address bindings there.
var AfterSave = func(dir string, cfg *Config) error { return nil }

// ResolvedHost is a host plus the group and env it inherits.
type ResolvedHost struct {
	Alias    string
	Group    string
	EnvName  string
	Env      *Env
	GroupDef *Group
	Host     *Host
}

// Selector chooses hosts. Empty means the configured default host.
// Hosts, groups, and tags are unioned. Env then filters the union.
type Selector struct {
	Hosts  []string
	Groups []string
	Tags   []string
	Env    string
}

func (s Selector) empty() bool {
	return len(s.Hosts) == 0 && len(s.Groups) == 0 && len(s.Tags) == 0 && s.Env == ""
}

// ValidName reports whether name can be an alias, group, env, or policy.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// Load reads hosts.yaml and checks the policy sidecar. A missing or empty file
// is a version-1 config with the four built-in env labels. Those labels are
// reset to their canonical fields on every load.
func Load(dir string) (*Config, error) {
	cfg, err := ReadUnverified(dir)
	if err != nil {
		return nil, err
	}
	if err := VerifyPolicy(dir, cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ReadUnverified parses hosts.yaml without checking policy.mac.
// policy sign uses it only after Verify reports that an older sidecar must be rewritten.
func ReadUnverified(dir string) (*Config, error) {
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg := &Config{Version: 1}
		return cfg, cfg.prepare()
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		cfg := &Config{Version: 1}
		return cfg, cfg.prepare()
	}
	if err := rejectHostEnv(data); err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if cfg.Version != 1 {
		return nil, fmt.Errorf("unsupported config version %d", cfg.Version)
	}
	if err := cfg.prepare(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Normalize restores locked built-in env fields and validates the document.
func (c *Config) Normalize() error { return c.prepare() }

// prepare inserts the locked built-in envs and validates the document.
func (c *Config) prepare() error {
	if c.Audit != nil && c.Audit.RetentionDays != 0 && (c.Audit.RetentionDays < 30 || c.Audit.RetentionDays > 3650) {
		return fmt.Errorf("audit.retentionDays must be 0 (disabled) or 30..3650")
	}
	if c.Version == 0 {
		c.Version = 1
	}
	c.ensureBuiltinEnvs()
	c.normalizeDangerous()
	return c.Validate()
}

// Save writes the full document atomically. Callers that hold the directory
// lock should use Save; everyone else should use Update.
func Save(dir string, cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("nil config")
	}
	if err := cfg.prepare(); err != nil {
		return err
	}
	if err := BeforeSave(dir, cfg); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	_ = enc.Close()
	if err := fsutil.WriteAtomic(filepath.Join(dir, FileName), buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := SignOnSave(dir, cfg); err != nil {
		return err
	}
	return AfterSave(dir, cfg)
}

// Update locks the config directory, reloads, applies fn, and saves when fn
// returns nil. A single-entry edit therefore rewrites the whole document from
// the latest on-disk copy instead of clobbering concurrent changes.
func Update(dir string, fn func(*Config) error) error {
	return fsutil.WithLock(dir, func() error {
		cfg, err := Load(dir)
		if err != nil {
			return err
		}
		if err := fn(cfg); err != nil {
			return err
		}
		return Save(dir, cfg)
	})
}

func (c *Config) validateSession() error {
	if c.Session == nil {
		return nil
	}
	if _, err := parseSessionDuration(c.Session.Idle); err != nil {
		return fmt.Errorf("session.idle: %w", err)
	}
	if _, err := parseSessionDuration(c.Session.MaxLife); err != nil {
		return fmt.Errorf("session.maxLife: %w", err)
	}
	return nil
}

func parseSessionDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "0" || raw == "0s" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	return d, nil
}

// Validate checks structural rules that must hold before a file is trusted.
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("nil config")
	}
	if err := c.validateSession(); err != nil {
		return err
	}
	if err := c.validateDangerous(); err != nil {
		return err
	}
	for name, env := range c.Envs {
		if !ValidName(name) {
			return fmt.Errorf("invalid env name %q", name)
		}
		if env == nil {
			return fmt.Errorf("env %q is null", name)
		}
		if !env.MaxMode.Valid() {
			return fmt.Errorf("env %q: maxMode must be readonly, standard, or admin", name)
		}
		if env.DefaultPolicy != "" && !ValidName(env.DefaultPolicy) {
			return fmt.Errorf("env %q: invalid defaultPolicy %q", name, env.DefaultPolicy)
		}
	}
	for name, pol := range c.Policies {
		if !ValidName(name) {
			return fmt.Errorf("invalid policy name %q", name)
		}
		if pol == nil {
			return fmt.Errorf("policy %q is null", name)
		}
		if pol.Mode != ModeUnset && !pol.Mode.Valid() {
			return fmt.Errorf("policy %q: invalid mode %q", name, pol.Mode)
		}
	}
	seen := map[string]string{}
	hosts := map[string]*Host{}
	for gname, g := range c.Groups {
		if !ValidName(gname) {
			return fmt.Errorf("invalid group name %q", gname)
		}
		if g == nil {
			return fmt.Errorf("group %q is null", gname)
		}
		if g.Env == "" {
			return fmt.Errorf("group %q: env is required", gname)
		}
		if _, ok := c.Envs[g.Env]; !ok {
			return fmt.Errorf("group %q: unknown env %q", gname, g.Env)
		}
		if g.Policy != "" && !ValidName(g.Policy) {
			return fmt.Errorf("group %q: invalid policy %q", gname, g.Policy)
		}
		for alias, h := range g.Hosts {
			if !ValidName(alias) {
				return fmt.Errorf("invalid host alias %q", alias)
			}
			if h == nil {
				return fmt.Errorf("host %q is null", alias)
			}
			if prev, ok := seen[alias]; ok {
				return fmt.Errorf("host alias %q appears in groups %q and %q", alias, prev, gname)
			}
			seen[alias] = gname
			if h.Host == "" {
				return fmt.Errorf("host %q: address is required", alias)
			}
			if h.User == "" {
				return fmt.Errorf("host %q: user is required", alias)
			}
			for _, ip := range []string{h.LANIP, h.PublicIP} {
				if ip != "" && net.ParseIP(ip) == nil {
					return fmt.Errorf("host %q: metadata IP must be an IP literal", alias)
				}
			}
			if len(h.Roles) > 32 || len(h.Entrypoints) > 32 {
				return fmt.Errorf("host %q: at most 32 metadata labels per list", alias)
			}
			for _, label := range append(append([]string{}, h.Roles...), h.Entrypoints...) {
				if len(label) > 128 || strings.ContainsAny(label, "\r\n\x00") {
					return fmt.Errorf("host %q: invalid metadata label", alias)
				}
			}
			if h.Port < 0 || h.Port > 65535 {
				return fmt.Errorf("host %q: invalid port %d", alias, h.Port)
			}
			if err := validateServices(alias, h.Services); err != nil {
				return err
			}
			switch h.Auth {
			case "", "password", "key", "agent":
			default:
				return fmt.Errorf("host %q: unsupported auth %q", alias, h.Auth)
			}
			if err := ValidateAgentKey(h.Auth, h.AgentKey); err != nil {
				return fmt.Errorf("host %q: %w", alias, err)
			}
			if h.Policy != "" && !ValidName(h.Policy) {
				return fmt.Errorf("host %q: invalid policy %q", alias, h.Policy)
			}
			h.Via = strings.TrimSpace(h.Via)
			hosts[alias] = h
		}
	}
	if err := validateVia(hosts); err != nil {
		return err
	}
	if c.Default != "" {
		if _, ok := seen[c.Default]; !ok {
			return fmt.Errorf("default host %q does not exist", c.Default)
		}
	}
	return nil
}

// Index returns every host keyed by alias.
func (c *Config) Index() map[string]ResolvedHost {
	out := map[string]ResolvedHost{}
	if c == nil {
		return out
	}
	for gname, g := range c.Groups {
		if g == nil {
			continue
		}
		env := c.Envs[g.Env]
		for alias, h := range g.Hosts {
			out[alias] = ResolvedHost{
				Alias:    alias,
				Group:    gname,
				EnvName:  g.Env,
				Env:      env,
				GroupDef: g,
				Host:     h,
			}
		}
	}
	return out
}

// Find returns the host and its group.
func (c *Config) Find(alias string) (ResolvedHost, bool) {
	h, ok := c.Index()[alias]
	return h, ok
}

// CheckJump reports whether via can be saved as alias's jump host.
// An empty via is a direct connection. The cycle and length checks run
// in Validate once the host is in the document.
func (c *Config) CheckJump(alias, via string) error {
	via = strings.TrimSpace(via)
	if via == "" {
		return nil
	}
	if !ValidName(via) || via == strings.TrimSpace(alias) {
		return fmt.Errorf("host %q: invalid jump host %q", alias, via)
	}
	if _, ok := c.Find(via); !ok {
		return fmt.Errorf("host %q: jump host %q does not exist", alias, via)
	}
	return nil
}

// JumpDependents lists hosts whose via field is alias.
func (c *Config) JumpDependents(alias string) []string {
	var out []string
	alias = strings.TrimSpace(alias)
	if c == nil || alias == "" {
		return out
	}
	for name, h := range c.Index() {
		if h.Host == nil || name == alias {
			continue
		}
		if strings.TrimSpace(h.Host.Via) == alias {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// ViaChainFrom returns the dial order for start: the outermost jump first
// and start last. A direct host is a one-element chain. Later hops are
// looked up in c. start itself is not replaced, so a planned destination
// keeps the address and credentials the caller already resolved.
func (c *Config) ViaChainFrom(start ResolvedHost) ([]ResolvedHost, error) {
	if start.Host == nil {
		return nil, fmt.Errorf("host %q is missing", start.Alias)
	}
	index := map[string]ResolvedHost{}
	if c != nil {
		index = c.Index()
	}
	var rev []ResolvedHost
	cur := start
	seen := map[string]bool{}
	for {
		if cur.Host == nil {
			return nil, fmt.Errorf("host %q is missing", cur.Alias)
		}
		if seen[cur.Alias] {
			return nil, fmt.Errorf("host %q: jump cycle", start.Alias)
		}
		seen[cur.Alias] = true
		rev = append(rev, cur)
		via := strings.TrimSpace(cur.Host.Via)
		if via == "" {
			break
		}
		if len(rev) >= MaxViaHops {
			return nil, fmt.Errorf("host %q: jump chain longer than %d", start.Alias, MaxViaHops)
		}
		next, ok := index[via]
		if !ok || next.Host == nil {
			return nil, fmt.Errorf("host %q: jump host %q does not exist", cur.Alias, via)
		}
		cur = next
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, nil
}

func validateVia(hosts map[string]*Host) error {
	for alias := range hosts {
		cur := alias
		seen := map[string]bool{}
		hops := 0
		for {
			h := hosts[cur]
			if h == nil {
				return fmt.Errorf("host %q is null", cur)
			}
			via := strings.TrimSpace(h.Via)
			if via == "" {
				break
			}
			if !ValidName(via) || via == cur {
				return fmt.Errorf("host %q: invalid jump host %q", cur, via)
			}
			if _, ok := hosts[via]; !ok {
				return fmt.Errorf("host %q: jump host %q does not exist", cur, via)
			}
			if seen[cur] {
				return fmt.Errorf("host %q: jump cycle", alias)
			}
			seen[cur] = true
			hops++
			if hops >= MaxViaHops {
				return fmt.Errorf("host %q: jump chain longer than %d", alias, MaxViaHops)
			}
			cur = via
		}
	}
	return nil
}

// Select resolves a selector to concrete hosts.
func (c *Config) Select(sel Selector) ([]ResolvedHost, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	index := c.Index()
	if sel.empty() {
		if c.Default == "" {
			return nil, fmt.Errorf("no host selected and no default host; pass -H, -g, or -t")
		}
		h, ok := index[c.Default]
		if !ok {
			return nil, fmt.Errorf("default host %q not found", c.Default)
		}
		return []ResolvedHost{h}, nil
	}
	var out []ResolvedHost
	seen := map[string]bool{}
	add := func(h ResolvedHost) {
		if seen[h.Alias] {
			return
		}
		seen[h.Alias] = true
		out = append(out, h)
	}
	explicit := map[string]bool{}
	for _, alias := range sel.Hosts {
		h, ok := index[alias]
		if !ok {
			return nil, fmt.Errorf("host %q not found", alias)
		}
		explicit[alias] = true
		add(h)
	}
	for _, gname := range sel.Groups {
		g, ok := c.Groups[gname]
		if !ok {
			return nil, fmt.Errorf("group %q not found", gname)
		}
		aliases := make([]string, 0, len(g.Hosts))
		for alias := range g.Hosts {
			aliases = append(aliases, alias)
		}
		sort.Strings(aliases)
		for _, alias := range aliases {
			add(index[alias])
		}
	}
	if len(sel.Tags) > 0 {
		var matched []string
		for alias, h := range index {
			if hasAnyTag(h.Host.Tags, sel.Tags) {
				matched = append(matched, alias)
			}
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("no host matches tags %v", sel.Tags)
		}
		sort.Strings(matched)
		for _, alias := range matched {
			add(index[alias])
		}
	}
	if sel.Env != "" {
		if _, ok := c.Envs[sel.Env]; !ok {
			return nil, fmt.Errorf("unknown env %q", sel.Env)
		}
		filtered := make([]ResolvedHost, 0, len(out))
		for _, h := range out {
			if h.EnvName != sel.Env {
				if explicit[h.Alias] {
					return nil, fmt.Errorf("host %q is in env %q, not %q", h.Alias, h.EnvName, sel.Env)
				}
				continue
			}
			filtered = append(filtered, h)
		}
		out = filtered
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no hosts selected")
	}
	return out, nil
}

func hasAnyTag(have, want []string) bool {
	set := map[string]bool{}
	for _, t := range have {
		set[t] = true
	}
	for _, t := range want {
		if set[t] {
			return true
		}
	}
	return false
}

// PasswordRefs returns every passwordRef currently in use.
func (c *Config) PasswordRefs() map[string]int {
	out := map[string]int{}
	for _, g := range c.Groups {
		if g == nil {
			continue
		}
		for _, h := range g.Hosts {
			if h != nil && h.PasswordRef != "" {
				out[h.PasswordRef]++
			}
		}
	}
	return out
}

func rejectHostEnv(data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	groups := mapChild(root, "groups")
	if groups == nil || groups.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(groups.Content); i += 2 {
		gname := groups.Content[i].Value
		gnode := groups.Content[i+1]
		hosts := mapChild(gnode, "hosts")
		if hosts == nil || hosts.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(hosts.Content); j += 2 {
			alias := hosts.Content[j].Value
			hnode := hosts.Content[j+1]
			if hnode.Kind != yaml.MappingNode {
				continue
			}
			for k := 0; k+1 < len(hnode.Content); k += 2 {
				if hnode.Content[k].Value == "env" {
					return fmt.Errorf("host %q in group %q cannot set env; env is inherited from the group", alias, gname)
				}
			}
		}
	}
	return nil
}

func mapChild(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// ExpandHome expands a leading ~/ using the current user's home directory.
func ExpandHome(path string) (string, error) {
	if path != "~" && len(path) >= 2 && path[:2] != "~/" && path[:2] != `~\` {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}

// ValidateAgentKey accepts an optional OpenSSH SHA256 public-key fingerprint.
func ValidateAgentKey(auth, fingerprint string) error {
	if fingerprint == "" {
		return nil
	}
	if auth != "agent" {
		return fmt.Errorf("agentKey requires agent authentication")
	}
	digest, err := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(fingerprint, "SHA256:"))
	if !strings.HasPrefix(fingerprint, "SHA256:") || err != nil || len(digest) != sha256.Size {
		return fmt.Errorf("agentKey must be an OpenSSH SHA256 fingerprint (see ssh-add -l)")
	}
	return nil
}
