package spapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sshKeysServer serves GET /sshkeys with listBody and records every POST as
// "<path> <name>".
func sshKeysServer(t *testing.T, listBody string, writes *[]string) *SSHKeysAPI {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			*writes = append(*writes, r.URL.Path+" "+body.Name)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"id": "key_new", "name": body.Name}})
			return
		}
		_, _ = w.Write([]byte(listBody))
	}))
	t.Cleanup(srv.Close)
	return NewSSHKeysAPI(NewClientWithBaseURL("cid", "key", srv.URL))
}

func TestEnsureRegistered(t *testing.T) {
	const mine = "SHA256:AbCd12/34+EfGh"
	old := []string{"serverpilot-mcp", "claude-mcp-serverpilot"}
	long := "serverpilot-mcp-" + strings.Repeat("a", 31)
	key := func(id, name, fp string) string {
		return `{"id":"` + id + `","name":"` + name + `","sha256_fingerprint":"` + fp + `"}`
	}
	for _, tc := range []struct {
		name, keyName, list, wantName, wantWrite string
		want                                     Registration
	}{
		{"nothing registered", "k", "", "k", "/sshkeys k", KeyRegistered},
		{"mine under a name I chose is left alone", "k", key("key_1", "serverpilot-mcp laptop", mine), "serverpilot-mcp laptop", "", KeyUnchanged},
		{"base64 padding is ignored", "k", key("key_1", "k", mine+"="), "k", "", KeyUnchanged},
		{"mine under an old default name is renamed", "k", key("key_1", "claude-mcp-serverpilot", mine), "k", "/sshkeys/key_1 k", KeyRenamed},
		{"mine under an old default name with suffix is renamed", "k", key("key_1", "serverpilot-mcp-AbCd1234", mine), "k", "/sshkeys/key_1 k", KeyRenamed},
		{"old default name set explicitly is kept", "serverpilot-mcp", key("key_1", "serverpilot-mcp", mine), "serverpilot-mcp", "", KeyUnchanged},
		{"old default with suffix is not renamed to itself", "serverpilot-mcp",
			key("key_1", "serverpilot-mcp-AbCd1234", mine) + "," + key("key_a", "serverpilot-mcp", "SHA256:other"), "serverpilot-mcp-AbCd1234", "", KeyUnchanged},
		{"rename avoids a coworker's name", "k", key("key_1", "serverpilot-mcp", mine) + "," + key("key_a", "k", "SHA256:other"),
			"k-AbCd1234", "/sshkeys/key_1 k-AbCd1234", KeyRenamed},
		{"coworker's old default name is never renamed", "k", key("key_a", "serverpilot-mcp", "SHA256:other"), "k", "/sshkeys k", KeyRegistered},
		{"someone else's key with my name is not mine", "k", key("key_a", "k", "SHA256:other"), "k-AbCd1234", "/sshkeys k-AbCd1234", KeyRegistered},
		{"no fingerprint never counts as a match", "k", key("key_a", "k", ""), "k-AbCd1234", "/sshkeys k-AbCd1234", KeyRegistered},
		{"name stays within ServerPilot's 50 characters", long, key("key_a", long, "SHA256:other"), long[:41] + "-AbCd1234", "/sshkeys " + long[:41] + "-AbCd1234", KeyRegistered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			got, reg, err := sshKeysServer(t, `{"data":[`+tc.list+`]}`, &writes).EnsureRegistered(tc.keyName, old, "ssh-ed25519 AAAA", mine)
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != tc.wantName || reg != tc.want || strings.Join(writes, ",") != tc.wantWrite {
				t.Errorf("name=%q registration=%v writes=%v", got.Name, reg, writes)
			}
		})
	}
}

func TestEnsureRegistered_RefusesWhenUniqueNameIsTakenToo(t *testing.T) {
	var writes []string
	api := sshKeysServer(t, `{"data":[{"id":"a","name":"k","sha256_fingerprint":"x"},{"id":"b","name":"k-AbCd1234","sha256_fingerprint":"y"}]}`, &writes)
	if _, _, err := api.EnsureRegistered("k", nil, "pub", "SHA256:AbCd12/34+EfGh"); err == nil || len(writes) != 0 {
		t.Errorf("err=%v writes=%v; must not pile up keys", err, writes)
	}
}

// The name is only a label, so a failed rename must not block SSH setup.
func TestEnsureRegistered_FailedRenameKeepsKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"key_1","name":"serverpilot-mcp","sha256_fingerprint":"SHA256:mine"}]}`))
	}))
	defer srv.Close()
	key, reg, err := NewSSHKeysAPI(NewClientWithBaseURL("cid", "key", srv.URL)).EnsureRegistered("k", []string{"serverpilot-mcp"}, "pub", "SHA256:mine")
	if err != nil || key.ID != "key_1" || key.Name != "serverpilot-mcp" || reg != KeyUnchanged {
		t.Errorf("key=%+v registration=%v err=%v", key, reg, err)
	}
}

func TestFindByFingerprint_EmptyMatchesNothing(t *testing.T) {
	var created []string
	key, err := sshKeysServer(t, `{"data":[{"id":"a","name":"k"}]}`, &created).FindByFingerprint("")
	if err != nil || key != nil {
		t.Errorf("key=%v err=%v", key, err)
	}
}
