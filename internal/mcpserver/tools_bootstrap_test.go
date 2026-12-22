package mcpserver

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	mcsh "github.com/februality/serverpilot-mcp/internal/ssh"
)

// useLocalKey gives d a real key pair on disk and returns its fingerprint.
func useLocalKey(t *testing.T, d *Deps) string {
	t.Helper()
	d.Cfg.SSHKeyPath = filepath.Join(t.TempDir(), "key")
	pair, err := mcsh.EnsureKeyPair(d.Cfg.SSHKeyPath, "test")
	if err != nil {
		t.Fatal(err)
	}
	fp, err := pair.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// sharedAccount is a ServerPilot account where a coworker's key is already
// registered under the default name and assigned to the only system user.
func sharedAccount(t *testing.T, writes *[]string) *Deps {
	t.Helper()
	const coworkers = `{"id":"key_A","name":"k","sha256_fingerprint":"SHA256:coworker"}`
	d, _ := newTestDeps(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			var body struct {
				Name     string `json:"name"`
				SSHKeyID string `json:"sshkey_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			*writes = append(*writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+body.Name+body.SSHKeyID))
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"id": "key_B", "name": body.Name}})
			return
		}
		switch r.URL.Path {
		case "/sysusers":
			_, _ = w.Write([]byte(`{"data":[{"id":"su_1","name":"alice","serverid":"s1"}]}`))
		case "/sshkeys", "/sysusers/su_1/sshkeys":
			_, _ = w.Write([]byte(`{"data":[` + coworkers + `]}`))
		default:
			w.WriteHeader(404)
		}
	})
	d.Cfg.SSHKeyName = "k"
	useLocalKey(t, d)
	return d
}

func TestSSHSetup_CoworkersKeyWithSameNameIsNotMine(t *testing.T) {
	var writes []string
	out := callText(t, handleSSHSetup(sharedAccount(t, &writes)), nil)
	if len(writes) != 2 || !strings.HasPrefix(writes[0], "POST /sshkeys k-") || writes[1] != "POST /sysusers/su_1/sshkeys key_B" {
		t.Errorf("writes = %v", writes)
	}
	if !strings.Contains(out, "Assigned to: alice") {
		t.Errorf("got %s", out)
	}
}

func TestSSHStatus_CoworkersKeyWithSameNameIsNotMine(t *testing.T) {
	var writes []string
	d := sharedAccount(t, &writes)
	for _, readOnly := range []bool{false, true} {
		d.Cfg.ReadOnly = readOnly
		out := callText(t, handleSSHStatus(d), nil)
		var st sshStatus
		if err := json.Unmarshal([]byte(out), &st); err != nil {
			t.Fatal(err)
		}
		if !st.LocalKeyExists || st.RegisteredWithServerPilot || st.ServerPilotKeyID != nil || len(st.Users) != 0 {
			t.Errorf("readOnly=%v: status claims the coworker's key: %s", readOnly, out)
		}
		// sp_ssh_setup does not exist in read-only mode, so don't suggest it.
		if st.Warning == "" || strings.Contains(st.Warning, "sp_ssh_setup") == readOnly {
			t.Errorf("readOnly=%v: warning = %q", readOnly, st.Warning)
		}
	}
}

func TestSSHRemove_NeverTouchesCoworkersKey(t *testing.T) {
	var writes []string
	d := sharedAccount(t, &writes)
	out := callText(t, handleSSHRemove(d), map[string]any{"delete_key": true})
	if len(writes) != 0 || !strings.Contains(out, "Nothing to remove") {
		t.Errorf("writes=%v out=%s", writes, out)
	}
	d.Cfg.SSHKeyPath = filepath.Join(t.TempDir(), "missing")
	out = callText(t, handleSSHRemove(d), map[string]any{"delete_key": true})
	if len(writes) != 0 || !strings.Contains(out, "Nothing to remove") {
		t.Errorf("no local key: writes=%v out=%s", writes, out)
	}
}
