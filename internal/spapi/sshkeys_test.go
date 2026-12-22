package spapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sshKeysServer serves GET /sshkeys with listBody and records the names of
// keys created through POST /sshkeys.
func sshKeysServer(t *testing.T, listBody string, created *[]string) *SSHKeysAPI {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			*created = append(*created, body.Name)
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
	long := "serverpilot-mcp-" + strings.Repeat("a", 31)
	for _, tc := range []struct {
		name, keyName, list, wantID, wantCreated string
	}{
		{"nothing registered", "k", `{"data":[]}`, "key_new", "k"},
		{"mine under another name is reused", "k",
			`{"data":[{"id":"key_1","name":"claude-mcp-serverpilot","sha256_fingerprint":"SHA256:AbCd12/34+EfGh"}]}`, "key_1", ""},
		{"base64 padding is ignored", "k",
			`{"data":[{"id":"key_1","name":"k","sha256_fingerprint":"SHA256:AbCd12/34+EfGh="}]}`, "key_1", ""},
		{"someone else's key with my name is not mine", "k",
			`{"data":[{"id":"key_a","name":"k","sha256_fingerprint":"SHA256:other"}]}`, "key_new", "k-AbCd1234"},
		{"no fingerprint never counts as a match", "k",
			`{"data":[{"id":"key_a","name":"k"}]}`, "key_new", "k-AbCd1234"},
		{"name stays within ServerPilot's 50 characters", long,
			`{"data":[{"id":"key_a","name":"` + long + `","sha256_fingerprint":"SHA256:other"}]}`, "key_new", long[:41] + "-AbCd1234"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var created []string
			key, wasCreated, err := sshKeysServer(t, tc.list, &created).EnsureRegistered(tc.keyName, "ssh-ed25519 AAAA", mine)
			if err != nil {
				t.Fatal(err)
			}
			if key.ID != tc.wantID || wasCreated != (tc.wantCreated != "") || strings.Join(created, ",") != tc.wantCreated {
				t.Errorf("id=%s wasCreated=%v created=%v", key.ID, wasCreated, created)
			}
		})
	}
}

func TestEnsureRegistered_RefusesWhenUniqueNameIsTakenToo(t *testing.T) {
	var created []string
	api := sshKeysServer(t, `{"data":[{"id":"a","name":"k","sha256_fingerprint":"x"},{"id":"b","name":"k-AbCd1234","sha256_fingerprint":"y"}]}`, &created)
	if _, _, err := api.EnsureRegistered("k", "pub", "SHA256:AbCd12/34+EfGh"); err == nil || len(created) != 0 {
		t.Errorf("err=%v created=%v; must not pile up keys", err, created)
	}
}

func TestFindByFingerprint_EmptyMatchesNothing(t *testing.T) {
	var created []string
	key, err := sshKeysServer(t, `{"data":[{"id":"a","name":"k"}]}`, &created).FindByFingerprint("")
	if err != nil || key != nil {
		t.Errorf("key=%v err=%v", key, err)
	}
}
