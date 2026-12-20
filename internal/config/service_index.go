package config

import (
	"path"
	"sort"
)

// ServiceInfo describes inventory declarations only. Never infer a live listener.
type ServiceInfo struct {
	Name       string   `json:"name"`
	Port       int      `json:"port,omitempty"`
	Logs       int      `json:"logs"`
	SharedLogs int      `json:"sharedLogs"`
	SharedPort bool     `json:"sharedPort,omitempty"`
	PortPeers  []string `json:"portPeers,omitempty"`
	LogPeers   []string `json:"logPeers,omitempty"`
}

// UniqueLogs keeps the first spelling of each registered path for probes.
func (svc *Service) UniqueLogs() []string {
	seen := map[string]bool{}
	var logs []string
	for _, file := range svc.Logs {
		key := path.Clean(file)
		if !seen[key] {
			seen[key] = true
			logs = append(logs, file)
		}
	}
	return logs
}

func (h *Host) ServiceIndex() []ServiceInfo {
	out := []ServiceInfo{}
	if h == nil {
		return out
	}
	ports := map[int][]string{}
	files := map[string][]string{}
	for name, svc := range h.Services {
		if svc == nil {
			continue
		}
		if svc.Port > 0 {
			ports[svc.Port] = append(ports[svc.Port], name)
		}
		for _, file := range svc.UniqueLogs() {
			key := path.Clean(file)
			files[key] = append(files[key], name)
		}
	}
	for name, svc := range h.Services {
		if svc == nil {
			continue
		}
		logs := svc.UniqueLogs()
		item := ServiceInfo{Name: name, Port: svc.Port, Logs: len(logs)}
		for _, peer := range ports[svc.Port] {
			if peer != name {
				item.PortPeers = append(item.PortPeers, peer)
			}
		}
		item.SharedPort = len(item.PortPeers) > 0
		seen := map[string]bool{}
		for _, file := range logs {
			peers := files[path.Clean(file)]
			if len(peers) > 1 {
				item.SharedLogs++
			}
			for _, peer := range peers {
				if peer != name && !seen[peer] {
					seen[peer] = true
					item.LogPeers = append(item.LogPeers, peer)
				}
			}
		}
		sort.Strings(item.PortPeers)
		sort.Strings(item.LogPeers)
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
