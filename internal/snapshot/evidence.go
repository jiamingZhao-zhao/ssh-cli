package snapshot

import (
	"slices"
	"strconv"
	"strings"
)

// Report adds derived guidance to public results only. The v1 store keeps
// bounded note codes, never tool output, paths from stderr or guidance text.
type Report struct {
	Sample
	Gaps []Gap `json:"gaps"`
}

type Gap struct {
	Metric string `json:"metric"`
	Reason string `json:"reason"`
	Next   string `json:"next"`
}

var checks = map[string]string{
	"blocked":               "Review the read policy for this target.",
	"confirmation_required": "Check the confirmation requirement with the operator.",
	"permission_denied":     "Check read permissions for the remote account.",
	"exit_127":              "Check that the required tool is available in the remote non-interactive shell.",
	"truncated":             "Check output limits and the size of the sampled data.",
	"unit_not_found":        "Verify the registered service name and its systemd unit.",
	"shared":                "Check which services share this log before attributing exceptions.",
	"no_timestamp":          "Check the timestamp format and whether the sampled log contains data.",
	"window_short":          "Check log volume, rotation and timezone. The sample starts too late.",
	"window_early":          "Check the latest log timestamp, timezone and remote clock.",
	"incomplete":            "Check coverage and attribution for every registered log source.",
	"mount_unobserved":      "Check mount visibility and the eight-mount sampling limit.",
	"unavailable":           "Review the probe audit and verify that the target supports this check.",
}

func (s Sample) Report() Report {
	r := Report{Sample: s, Gaps: []Gap{}}
	// Older snapshots only have generic notes. Never turn an absent value
	// into zero or infer a specific cause from missing data alone.
	add := func(prefix, metric, fallback string) {
		seen := map[string]bool{}
		needsConfirmation := prefix != "logs" && slices.Contains(s.Notes, prefix+"_confirmation_required")
		for _, note := range s.Notes {
			code, ok := strings.CutPrefix(note, prefix+"_")
			if !ok || checks[code] == "" || seen[code] || code == fallback {
				continue
			}
			if needsConfirmation && code == "blocked" {
				continue
			}
			seen[code] = true
			r.Gaps = append(r.Gaps, Gap{metric, code, checks[code]})
		}
		if len(seen) == 0 {
			r.Gaps = append(r.Gaps, Gap{metric, fallback, checks[fallback]})
		}
	}
	if s.CPU == nil {
		add("cpu", "cpu", "unavailable")
	}
	if s.Memory == nil {
		add("memory", "memory", "unavailable")
	}
	if len(s.Disks) == 0 {
		add("disk", "disk", "unavailable")
	}
	if s.Service != "" {
		if s.State == "" {
			add("systemd", "systemd", "unavailable")
		}
		if s.Port > 0 && s.Listening == nil {
			add("port", "tcp:"+strconv.Itoa(s.Port), "unavailable")
		}
		if s.Sources > 0 && (s.Exceptions == nil || s.Covered != s.Sources) {
			add("logs", "exceptions15m", "incomplete")
		}
	}
	return r
}

func (r *Report) checkMount(mount string) {
	if _, ok := r.Disks[mount]; !ok && len(r.Disks) > 0 {
		r.Gaps = append(r.Gaps, Gap{"disk:" + mount, "mount_unobserved", checks["mount_unobserved"]})
	}
}

// CaptureFailure describes which stage prevented a snapshot from being saved.
// The wrapped error retains the CLI exit status and is never serialized here.
type CaptureFailure struct {
	Stage string `json:"stage"`
	Gaps  []Gap  `json:"gaps,omitempty"`
	Cause error  `json:"-"`
}

func (e *CaptureFailure) Error() string { return e.Cause.Error() }
func (e *CaptureFailure) Unwrap() error { return e.Cause }
