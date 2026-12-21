//go:build linux || darwin

package buildjob

import (
	"os"
	"path/filepath"
	"testing"
)

// Even when the test process is scheduled, fixtures must never enroll
// their workspaces or contact the host registry.
func TestMain(m *testing.M) {
	path, err := filepath.Abs("../testdata/xdocker-resource")
	if err != nil || os.Setenv("XDOCKER_RESOURCE_CLI", path) != nil {
		panic("TEST_RESOURCE_CLI")
	}
	os.Exit(m.Run())
}
