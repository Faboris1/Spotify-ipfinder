//go:build !windows

package hosts

import (
	"os/exec"
	"testing"
)

func TestHideConsoleCmd_Noop(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("true")
	hideConsoleCmd(cmd)
	if cmd.SysProcAttr != nil {
		t.Fatalf("SysProcAttr = %+v; want nil", cmd.SysProcAttr)
	}
}
