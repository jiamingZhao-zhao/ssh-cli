package testsecrets

import (
	"errors"
	"os"
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/secrets"
)

type unavailableKeyring struct{}

func (unavailableKeyring) Get(string, string) (string, error) { return "", secrets.ErrNotFound }
func (unavailableKeyring) Set(string, string, string) error {
	return errors.New("OS keyring disabled in tests")
}

// RunWithIsolatedKeyring ensures fixture packages use their own temp-directory
// key or a key explicitly provided by a test. In particular, parallel packages
// must never read or update the same Windows credential store on the runner.
func RunWithIsolatedKeyring(m *testing.M) {
	restore := secrets.SetTestKeyring(unavailableKeyring{})
	defer restore()
	// Commands without an explicit --config must not touch the user's profile.
	dir, err := os.MkdirTemp("", "ssh-cli-tests-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Setenv("SSH_CLI_HOME", dir); err != nil {
		panic(err)
	}
	if err := os.Unsetenv("SSH_CLI_MASTER_KEY"); err != nil {
		panic(err)
	}
	m.Run()
}
