package cli

import (
	"fmt"
	"strings"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
	"github.com/jiamingZhao-zhao/ssh-cli/internal/remote"
	"github.com/spf13/cobra"
)

func (a *App) hostService() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Register a service name, listen port and known logs on a host",
	}
	cmd.AddCommand(a.hostServiceSet(), a.hostServiceUnset())
	return cmd
}

func (a *App) hostServiceSet() *cobra.Command {
	var port int
	var logs []string
	cmd := &cobra.Command{
		Use:   "set <alias> <name>",
		Short: "Register or update one service (does not change SSH routing)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			alias, name := args[0], args[1]
			if !config.ValidName(name) {
				return fmt.Errorf("invalid service name %q", name)
			}
			if port < 0 || port > 65535 {
				return fmt.Errorf("invalid port %d", port)
			}
			paths := splitList(logs)
			for _, p := range paths {
				if _, err := remote.ValidateRemotePath(p); err != nil {
					return err
				}
				if !strings.HasPrefix(p, "/") {
					return fmt.Errorf("log path must be absolute")
				}
			}
			if !cmd.Flags().Changed("port") && !cmd.Flags().Changed("log") {
				return fmt.Errorf("pass --port or at least one --log")
			}
			return config.Update(a.Dir, func(cfg *config.Config) error {
				h, ok := cfg.Find(alias)
				if !ok {
					return fmt.Errorf("unknown host %s", alias)
				}
				if h.Host.Services == nil {
					h.Host.Services = map[string]*config.Service{}
				}
				key := serviceKey(h.Host.Services, name)
				svc := h.Host.Services[key]
				if svc == nil {
					svc = &config.Service{}
					h.Host.Services[name] = svc
					key = name
				}
				if cmd.Flags().Changed("port") {
					svc.Port = port
				}
				if cmd.Flags().Changed("log") {
					svc.Logs = paths
				}
				if svc.Port == 0 && len(svc.Logs) == 0 {
					return fmt.Errorf("service %s needs a port or a log path", name)
				}
				return nil
			})
		},
	}
	cmd.Flags().IntVar(&port, "port", 0, "listening port; 0 clears it when the flag is passed")
	cmd.Flags().StringArrayVar(&logs, "log", nil, "absolute log path, repeatable; replaces the list")
	return cmd
}

func (a *App) hostServiceUnset() *cobra.Command {
	return &cobra.Command{
		Use:   "unset <alias> <name>",
		Short: "Remove a registered service",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return config.Update(a.Dir, func(cfg *config.Config) error {
				h, ok := cfg.Find(args[0])
				if !ok {
					return fmt.Errorf("unknown host %s", args[0])
				}
				key := serviceKey(h.Host.Services, args[1])
				if key == "" {
					return fmt.Errorf("host %s has no service %s", args[0], args[1])
				}
				delete(h.Host.Services, key)
				if len(h.Host.Services) == 0 {
					h.Host.Services = nil
				}
				return nil
			})
		},
	}
}

func serviceKey(services map[string]*config.Service, name string) string {
	for key := range services {
		if strings.EqualFold(key, name) {
			return key
		}
	}
	return ""
}
