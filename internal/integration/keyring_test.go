package integration

import (
	"testing"

	"github.com/jiamingZhao-zhao/ssh-cli/internal/testsecrets"
)

func TestMain(m *testing.M) {
	testsecrets.RunWithIsolatedKeyring(m)
}
