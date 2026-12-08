package cli

import (
	"strings"
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/config"
)

func TestCMDSingleQuoteWarning(t *testing.T) {
	for _, tc := range []struct {
		name string
		goos string
		args []string
		want bool
	}{
		{"cmd pasted wrapper", "windows", []string{"'systemctl", "status", "nginx'"}, true},
		{"posix literal", "linux", []string{"'systemctl", "status", "nginx'"}, false},
		{"single script argument", "windows", []string{"echo $PATH"}, false},
		{"deliberate one argument quotes", "windows", []string{"'echo something'"}, false},
		{"quotes as normal argv data", "windows", []string{"printf", "%s", "'data'"}, false},
		{"unpaired quotes", "windows", []string{"'systemctl", "status", "nginx"}, false},
		{"separate normal arguments", "windows", []string{"systemctl", "status", "nginx"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := shellCommand(tc.args)
			got := cmdSingleQuoteWarning(tc.goos, tc.args)
			if (got != "") != tc.want || shellCommand(tc.args) != before {
				t.Fatalf("unexpected advisory %q or changed argv", got)
			}
			if tc.want && (!strings.Contains(got, "cmd.exe") || !strings.Contains(got, "double quotes")) {
				t.Fatalf("missing shell-specific guidance: %s", got)
			}
		})
	}
}

func TestConfirmationHandoffShowsSafeLocalPolicyInspection(t *testing.T) {
	h := config.ResolvedHost{Alias: "fixture", EnvName: "test", Group: "lab"}
	got := confirmationHandoff(h, "windows")
	for _, want := range []string{"remote operation was not started", "visible CMD or PowerShell", "ssh-cli policy show -H fixture --group lab --env test"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q: %s", want, got)
		}
	}
	h.Alias = "fixture name"
	if got := confirmationHandoff(h, "linux"); strings.Contains(got, "ssh-cli policy show") || !strings.Contains(got, "visible terminal") {
		t.Fatalf("unsafe or wrong-platform handoff: %s", got)
	}
}
