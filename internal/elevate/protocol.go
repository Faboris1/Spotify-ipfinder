package elevate

// DefaultMaxJSONBytes is the default size limit used when ReadJSONBounded
// receives a non-positive maxBytes value.
const DefaultMaxJSONBytes int64 = 1 << 20

// ElevatedApplyRequest describes a hosts update performed by an elevated helper.
type ElevatedApplyRequest struct {
	HostsPath       string            `json:"hosts_path"`
	BackupDir       string            `json:"backup_dir"`
	IP              string            `json:"ip"`
	Domains         []string          `json:"domains"`
	DomainOverrides map[string]string `json:"domain_overrides,omitempty"`
	ManagedHosts    []string          `json:"managed_hosts"`
	KeepBackups     int               `json:"keep_backups"`
	FlushDNS        bool              `json:"flush_dns"`
	Lang            string            `json:"lang,omitempty"`
	ResultPath      string            `json:"result_path"`
	IPCResultName   string            `json:"ipc_result_name,omitempty"`
}

// ElevatedUpdateRequest describes a self-update performed by an elevated helper.
// The helper fetches, downloads, and SHA-256 verifies the release itself into
// an Admin-owned staging directory and never trusts user-supplied binaries.
type ElevatedUpdateRequest struct {
	TargetExe     string `json:"target_exe"`
	SecondaryExe  string `json:"secondary_exe,omitempty"`
	ExpectedTag   string `json:"expected_tag,omitempty"`
	CurrentVer    string `json:"current_ver,omitempty"`
	Lang          string `json:"lang,omitempty"`
	ResultPath    string `json:"result_path,omitempty"`
	IPCResultName string `json:"ipc_result_name,omitempty"`
}

// ElevatedActionRequest describes a hosts cleanup/restore action performed by
// an elevated helper.
type ElevatedActionRequest struct {
	HostsPath     string   `json:"hosts_path"`
	BackupDir     string   `json:"backup_dir"`
	ManagedHosts  []string `json:"managed_hosts"`
	FlushDNS      bool     `json:"flush_dns"`
	Lang          string   `json:"lang,omitempty"`
	ResultPath    string   `json:"result_path"`
	IPCResultName string   `json:"ipc_result_name,omitempty"`
}

// ElevatedAutostartRequest carries optional localization and IPC metadata for
// an elevated autostart helper invocation.
type ElevatedAutostartRequest struct {
	Lang          string `json:"lang,omitempty"`
	ResultPath    string `json:"result_path,omitempty"`
	IPCResultName string `json:"ipc_result_name,omitempty"`
}

// ElevatedResult is the JSON response written by an elevated helper.
type ElevatedResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Changed bool   `json:"changed,omitempty"`
}
