package autostart

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Faboris1/Spotify-ipfinder/internal/winutil"
)

const (
	taskSchemaNS      = "http://schemas.microsoft.com/windows/2004/02/mit/task"
	taskArguments     = "--tray --silent"
	adminOnlyFileSDDL = "D:P(A;;FA;;;SY)(A;;FA;;;BA)"
)

type scheduledTaskXML struct {
	XMLName          xml.Name             `xml:"Task"`
	Version          string               `xml:"version,attr"`
	Xmlns            string               `xml:"xmlns,attr"`
	RegistrationInfo taskRegistrationInfo `xml:"RegistrationInfo"`
	Triggers         taskTriggers         `xml:"Triggers"`
	Principals       taskPrincipals       `xml:"Principals"`
	Settings         taskSettings         `xml:"Settings"`
	Actions          taskActions          `xml:"Actions"`
}

type taskRegistrationInfo struct {
	Description string `xml:"Description"`
}

type taskTriggers struct {
	LogonTrigger taskLogonTrigger `xml:"LogonTrigger"`
}

type taskLogonTrigger struct {
	Enabled bool   `xml:"Enabled"`
	UserID  string `xml:"UserId,omitempty"`
}

type taskPrincipals struct {
	Principal taskPrincipal `xml:"Principal"`
}

type taskPrincipal struct {
	ID        string `xml:"id,attr"`
	UserID    string `xml:"UserId"`
	LogonType string `xml:"LogonType"`
	RunLevel  string `xml:"RunLevel"`
}

type taskSettings struct {
	MultipleInstancesPolicy    string          `xml:"MultipleInstancesPolicy"`
	DisallowStartIfOnBatteries bool            `xml:"DisallowStartIfOnBatteries"`
	StopIfGoingOnBatteries     bool            `xml:"StopIfGoingOnBatteries"`
	AllowHardTerminate         bool            `xml:"AllowHardTerminate"`
	StartWhenAvailable         bool            `xml:"StartWhenAvailable"`
	RunOnlyIfNetworkAvailable  bool            `xml:"RunOnlyIfNetworkAvailable"`
	IdleSettings               taskIdleSetting `xml:"IdleSettings"`
	AllowStartOnDemand         bool            `xml:"AllowStartOnDemand"`
	Enabled                    bool            `xml:"Enabled"`
	Hidden                     bool            `xml:"Hidden"`
	RunOnlyIfIdle              bool            `xml:"RunOnlyIfIdle"`
	WakeToRun                  bool            `xml:"WakeToRun"`
	ExecutionTimeLimit         string          `xml:"ExecutionTimeLimit"`
	Priority                   int             `xml:"Priority"`
}

type taskIdleSetting struct {
	StopOnIdleEnd bool `xml:"StopOnIdleEnd"`
	RestartOnIdle bool `xml:"RestartOnIdle"`
}

type taskActions struct {
	Context string   `xml:"Context,attr"`
	Exec    taskExec `xml:"Exec"`
}

type taskExec struct {
	Command          string `xml:"Command"`
	Arguments        string `xml:"Arguments"`
	WorkingDirectory string `xml:"WorkingDirectory"`
}

func isValidSID(sid string) bool {
	if len(sid) == 0 || len(sid) > 184 || !strings.HasPrefix(sid, "S-1-") {
		return false
	}
	parts := strings.Split(sid[len("S-1-"):], "-")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if len(p) == 0 {
			return false
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

// buildTaskXML constructs a Windows Task Scheduler 1.2 XML definition using
// encoding/xml so executable and working directory paths are always escaped.
func buildTaskXML(exePath, workingDir, userSID string) ([]byte, error) {
	exe := strings.TrimSpace(exePath)
	workDir := strings.TrimSpace(workingDir)
	sid := strings.TrimSpace(userSID)
	if exe == "" || workDir == "" {
		return nil, errors.New("task executable and working directory must not be empty")
	}
	if !isValidSID(sid) {
		return nil, fmt.Errorf("invalid task user SID %q", sid)
	}
	doc := scheduledTaskXML{
		Version:          "1.2",
		Xmlns:            taskSchemaNS,
		RegistrationInfo: taskRegistrationInfo{Description: "Spotify-ipfinder system tray"},
		Triggers:         taskTriggers{LogonTrigger: taskLogonTrigger{Enabled: true, UserID: sid}},
		Principals: taskPrincipals{Principal: taskPrincipal{
			ID: "Author", UserID: sid, LogonType: "InteractiveToken", RunLevel: "HighestAvailable",
		}},
		Settings: defaultTaskSettings(),
		Actions: taskActions{
			Context: "Author",
			Exec:    taskExec{Command: exe, Arguments: taskArguments, WorkingDirectory: workDir},
		},
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal task XML: %w", err)
	}
	return append([]byte(xml.Header), append(body, '\n')...), nil
}

func defaultTaskSettings() taskSettings {
	return taskSettings{
		MultipleInstancesPolicy:    "IgnoreNew",
		DisallowStartIfOnBatteries: false,
		StopIfGoingOnBatteries:     false,
		AllowHardTerminate:         true,
		StartWhenAvailable:         false,
		RunOnlyIfNetworkAvailable:  false,
		IdleSettings:               taskIdleSetting{StopOnIdleEnd: false, RestartOnIdle: false},
		AllowStartOnDemand:         true,
		Enabled:                    true,
		Hidden:                     false,
		RunOnlyIfIdle:              false,
		WakeToRun:                  false,
		ExecutionTimeLimit:         "PT0S",
		Priority:                   7,
	}
}

func writeTaskXMLTemp(dir string, data []byte) (string, error) {
	if err := winutil.CheckNoSymlinkAncestors(dir); err != nil {
		return "", fmt.Errorf("validate task XML dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".autostart-task-*.xml")
	if err != nil {
		return "", fmt.Errorf("create task XML temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := writeBytesSyncClose(tmp, data); err != nil {
		cleanup()
		return "", err
	}
	if err := restrictTaskXMLFile(tmpPath); err != nil {
		cleanup()
		return "", err
	}
	return tmpPath, nil
}

func writeBytesSyncClose(f *os.File, data []byte) error {
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func restrictTaskXMLFile(path string) error {
	if runtime.GOOS != "windows" {
		return os.Chmod(path, 0o600)
	}
	if winutil.IsElevated() {
		return winutil.ApplyProtectedSDDL(path, adminOnlyFileSDDL)
	}
	return nil
}

func taskXMLTempDir(target string) string {
	dir := filepath.Dir(target)
	if info, err := os.Lstat(dir); err == nil && info.IsDir() {
		return dir
	}
	return os.TempDir()
}
