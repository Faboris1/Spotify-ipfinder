//go:build windows

package hosts

import (
	"os/exec"
	"testing"
)

func TestHideConsoleCmd_Windows(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("ipconfig.exe")
	hideConsoleCmd(cmd)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags != 0x08000000 {
		t.Fatalf("SysProcAttr = %+v; want HideWindow + CREATE_NO_WINDOW", cmd.SysProcAttr)
	}
}
