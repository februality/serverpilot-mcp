package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/februality/serverpilot-mcp/internal/spapi"
)

func TestCheckSSH(t *testing.T) {
	const list = `{"data":[{"id":"key_1","name":"k","sha256_fingerprint":"SHA256:mine"}]}`
	const users = `{"data":{"id":"key_1","sysusers":[
		{"id":"u1","name":"alice","serverid":"s1"},{"id":"u2","name":"bob","serverid":"s1"},
		{"id":"u3","name":"carol","serverid":"s2"},{"id":"u4","name":"gone","serverid":"s_deleted"}]}}`
	servers := []spapi.SPServer{{ID: "s1", Name: "web1", LastAddress: "192.0.2.1"}, {ID: "s2", Name: "web2", LastAddress: "192.0.2.2"}}
	for _, tc := range []struct {
		name, fingerprint, detail string
		loginErr                  error
		wantErr                   bool
		wantLogins, wantOut       string
	}{
		{"key works", "SHA256:mine", users, nil, false, "alice@192.0.2.1,carol@192.0.2.2", "✓ SSH login works"},
		{"login refused", "SHA256:mine", users, errors.New("unable to authenticate"), true, "alice@192.0.2.1,carol@192.0.2.2", "unable to authenticate"},
		{"not registered", "SHA256:someone-else", users, nil, true, "", "not registered"},
		{"registered but unassigned", "SHA256:mine", `{"data":{"id":"key_1","sysusers":[]}}`, nil, false, "", "not assigned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sshkeys/key_1" {
					_, _ = w.Write([]byte(tc.detail))
					return
				}
				_, _ = w.Write([]byte(list))
			}))
			defer srv.Close()
			var logins []string
			var out bytes.Buffer
			err := checkSSH(&out, spapi.NewSSHKeysAPI(spapi.NewClientWithBaseURL("c", "k", srv.URL)), servers, tc.fingerprint, "serverpilot-mcp setup",
				func(host, user string) error { logins = append(logins, user+"@"+host); return tc.loginErr })
			if (err != nil) != tc.wantErr || strings.Join(logins, ",") != tc.wantLogins || !strings.Contains(out.String(), tc.wantOut) {
				t.Errorf("err=%v logins=%v out=%s", err, logins, out.String())
			}
		})
	}
}

func TestCheckSSH_SaysWhichServersWereTested(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sshkeys/key_1" {
			_, _ = w.Write([]byte(`{"data":{"id":"key_1","sysusers":[
				{"id":"u1","name":"a","serverid":"s1"},{"id":"u2","name":"b","serverid":"s2"},
				{"id":"u3","name":"c","serverid":"s3"},{"id":"u4","name":"d","serverid":"s4"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"key_1","name":"k","sha256_fingerprint":"SHA256:mine"}]}`))
	}))
	defer srv.Close()
	all := []spapi.SPServer{
		{ID: "s1", Name: "web1", LastAddress: "192.0.2.1"}, {ID: "s2", Name: "web2", LastAddress: "192.0.2.2"},
		{ID: "s3", Name: "web3", LastAddress: "192.0.2.3"}, {ID: "s4", Name: "web4", LastAddress: "192.0.2.4"},
	}
	run := func(servers []spapi.SPServer) string {
		var out bytes.Buffer
		if err := checkSSH(&out, spapi.NewSSHKeysAPI(spapi.NewClientWithBaseURL("c", "k", srv.URL)), servers, "SHA256:mine", "setup",
			func(string, string) error { return nil }); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	const note = "Testing SSH login on a sample of 3 of your 4 servers; the others are not checked:"
	out := run(all)
	if i := strings.Index(out, note); i < 0 || i > strings.Index(out, "SSH login works") || strings.Count(out, "SSH login works") != 3 {
		t.Errorf("sample:\n%s", out)
	}
	if out := run(all[:3]); strings.Contains(out, "sample") || strings.Count(out, "SSH login works") != 3 {
		t.Errorf("every server tested, so no sample note expected:\n%s", out)
	}
}
