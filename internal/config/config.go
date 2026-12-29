// Package config holds environment-variable defaults (SP_SSH_KEY_PATH,
// SP_CACHE_TTL_SECONDS, etc.) and the small helpers that resolve them
// alongside stored credentials.
package config

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/februality/serverpilot-mcp/internal/creds"
)

type Config struct {
	// Account is the named ServerPilot account this process is bound to,
	// or "" (creds.LegacyAccount) for an unnamed/pre-multi-account install.
	// Driven by SP_ACCOUNT and surfaced for status/doctor output.
	Account           string
	ClientID          string
	APIKey            string
	CredsSource       creds.Source
	SSHKeyPath        string
	SSHKeyName        string
	KnownHostsPath    string
	CacheTTLSeconds   int
	SSHTimeoutMs      int
	SiteExecTimeoutMs int
	InsecureHostKey   bool
	// ReadOnly hides every mutating tool from the MCP server's tools/list.
	// Driven by SP_READ_ONLY (1/true/yes). Off by default.
	ReadOnly bool
	// TransferDir is the only local directory site_download_file may write
	// into and site_upload_file may read from. Driven by SP_TRANSFER_DIR.
	TransferDir string
}

const (
	DefaultSSHKeyPath        = "~/.ssh/serverpilot-mcp"
	DefaultKnownHostsPath    = "~/.ssh/serverpilot-mcp_known_hosts"
	DefaultCacheTTLSec       = 300
	DefaultSSHTimeout        = 30000
	DefaultSiteExecTimeoutMs = 120000
	DefaultTransferDir       = "~/Downloads/serverpilot-mcp"
)

// ErrNoCredentials is returned by Load when neither environment vars nor
// the credentials store contain ServerPilot credentials. CLI callers can
// detect this and print a "run `serverpilot-mcp setup`" message.
var ErrNoCredentials = errors.New("no ServerPilot credentials configured")

// AccountDefaults returns the per-account SSH key path and known_hosts path
// (for the legacy unnamed account, the pre-multi-account paths unchanged), and
// the name to register the key under. That name is the same for every account:
// it tells the people sharing a ServerPilot account whose key it is.
func AccountDefaults(account string) (sshKeyPath, sshKeyName, knownHostsPath string) {
	if account == creds.LegacyAccount {
		return DefaultSSHKeyPath, defaultSSHKeyName(), DefaultKnownHostsPath
	}
	suffix := "-" + account
	return DefaultSSHKeyPath + suffix,
		defaultSSHKeyName(),
		"~/.ssh/serverpilot-mcp" + suffix + "_known_hosts"
}

const (
	sshKeyNamePrefix = "serverpilot-mcp"
	// maxSSHKeyNameLen is ServerPilot's limit on SSH key names.
	maxSSHKeyNameLen = 50
)

// OldSSHKeyNames returns the names earlier versions registered this account's
// key under. They were the same on every computer.
func OldSSHKeyNames(account string) []string {
	suffix := ""
	if account != creds.LegacyAccount {
		suffix = "-" + account
	}
	return []string{sshKeyNamePrefix + suffix, "claude-mcp-serverpilot" + suffix}
}

// defaultSSHKeyName identifies the person and computer the key belongs to,
// e.g. "serverpilot-mcp-andrew@studio".
func defaultSSHKeyName() string {
	var username string
	if u, err := user.Current(); err == nil {
		username = u.Username
	}
	host, _ := os.Hostname()
	return sshKeyNameFor(username, host)
}

func sshKeyNameFor(username, host string) string {
	// Windows reports DOMAIN\user.
	username = keyNameChars(username[strings.LastIndex(username, `\`)+1:])
	host, _, _ = strings.Cut(host, ".")
	host = keyNameChars(host)

	name := sshKeyNamePrefix
	switch {
	case username != "" && host != "":
		name += "-" + username + "@" + host
	case username+host != "":
		name += "-" + username + host
	}
	return name[:min(len(name), maxSSHKeyNameLen)]
}

// keyNameChars drops everything but ASCII letters, digits and "._-".
// ServerPilot rejects some punctuation in key names.
func keyNameChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r) {
			return r
		}
		return -1
	}, s)
}

// Load resolves all configuration. Credentials come from env > keychain >
// file (see internal/creds). Other settings come from env vars only.
func Load() (*Config, error) {
	account := os.Getenv("SP_ACCOUNT")
	resolved, err := creds.ResolveAPICredentialsFor(account)
	if err != nil {
		return nil, err
	}
	if resolved.Source == creds.SourceNotFound {
		return nil, ErrNoCredentials
	}

	defKeyPath, defKeyName, defKnownHosts := AccountDefaults(account)

	sshKeyPath := os.Getenv("SP_SSH_KEY_PATH")
	if sshKeyPath == "" {
		sshKeyPath = defKeyPath
	}
	expanded, err := ExpandHome(sshKeyPath)
	if err != nil {
		return nil, err
	}

	sshKeyName := os.Getenv("SP_SSH_KEY_NAME")
	if sshKeyName == "" {
		sshKeyName = defKeyName
	}

	knownHostsPath := os.Getenv("SP_KNOWN_HOSTS_PATH")
	if knownHostsPath == "" {
		knownHostsPath = defKnownHosts
	}
	expandedKnownHosts, err := ExpandHome(knownHostsPath)
	if err != nil {
		return nil, err
	}

	transferDir := os.Getenv("SP_TRANSFER_DIR")
	if transferDir == "" {
		transferDir = DefaultTransferDir
	}
	expandedTransfer, err := ExpandHome(transferDir)
	if err != nil {
		return nil, err
	}
	// A relative value would otherwise resolve against whatever directory the
	// MCP client happens to launch the server from.
	if expandedTransfer, err = filepath.Abs(expandedTransfer); err != nil {
		return nil, err
	}

	return &Config{
		Account:           account,
		ClientID:          resolved.ClientID,
		APIKey:            resolved.APIKey,
		CredsSource:       resolved.Source,
		SSHKeyPath:        expanded,
		SSHKeyName:        sshKeyName,
		KnownHostsPath:    expandedKnownHosts,
		CacheTTLSeconds:   intEnv("SP_CACHE_TTL_SECONDS", DefaultCacheTTLSec),
		SSHTimeoutMs:      intEnv("SP_SSH_TIMEOUT_MS", DefaultSSHTimeout),
		SiteExecTimeoutMs: intEnv("SP_SITE_EXEC_TIMEOUT_MS", DefaultSiteExecTimeoutMs),
		InsecureHostKey:   os.Getenv("SP_INSECURE_DISABLE_HOST_KEY_CHECK") == "1",
		ReadOnly:          boolEnv("SP_READ_ONLY"),
		TransferDir:       expandedTransfer,
	}, nil
}

// IsTrueEnv parses 1/true/yes/on (case-insensitive, trimmed) as true.
// Anything else, including unset and empty, is false. Shared with callers
// that need to interpret env-var-shaped values (e.g. status, doctor).
func IsTrueEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func boolEnv(name string) bool {
	return IsTrueEnv(os.Getenv(name))
}

func ExpandHome(p string) (string, error) {
	if !strings.HasPrefix(p, "~") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, p[1:]), nil
}

func intEnv(name string, def int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
