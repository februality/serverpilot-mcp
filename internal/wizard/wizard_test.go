package wizard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/februality/serverpilot-mcp/internal/spapi"
	mcsh "github.com/februality/serverpilot-mcp/internal/ssh"
)

func TestBootstrapSSH_CoworkersKeyWithSameNameIsNotMine(t *testing.T) {
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			writes = append(writes, r.URL.Path+" "+body.Name)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"id": "key_B", "name": body.Name}})
			return
		}
		switch r.URL.Path {
		case "/sysusers":
			_, _ = w.Write([]byte(`{"data":[{"id":"su_1","name":"alice","serverid":"s1"}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"key_A","name":"k","sha256_fingerprint":"SHA256:coworker"}]}`))
		}
	}))
	defer srv.Close()
	client := spapi.NewClientWithBaseURL("cid", "key", srv.URL)
	var out bytes.Buffer
	opts := Options{Unattended: true, SSHKeyPath: filepath.Join(t.TempDir(), "key"), SSHKeyName: "k"}
	if err := bootstrapSSH(&out, opts, spapi.NewSSHKeysAPI(client), spapi.NewSysUsersAPI(client, spapi.NewTTLCache(60))); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 || !strings.HasPrefix(writes[0], "/sshkeys k-") || !strings.HasPrefix(writes[1], "/sysusers/su_1/sshkeys") {
		t.Errorf("writes = %v\n%s", writes, out.String())
	}
}

// Named accounts had their own old default, so the account must reach the lookup.
func TestBootstrapSSH_RenamesOldDefaultName(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "key")
	pair, err := mcsh.EnsureKeyPair(keyPath, "test")
	if err != nil {
		t.Fatal(err)
	}
	fp, err := pair.Fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			writes = append(writes, r.URL.Path+" "+body.Name)
			_, _ = w.Write([]byte(`{"data":{}}`))
			return
		}
		if r.URL.Path == "/sysusers" {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"key_A","name":"claude-mcp-serverpilot-acme","sha256_fingerprint":"` + fp + `"}]}`))
	}))
	defer srv.Close()
	client := spapi.NewClientWithBaseURL("cid", "key", srv.URL)
	var out bytes.Buffer
	opts := Options{Unattended: true, Account: "acme", SSHKeyPath: keyPath, SSHKeyName: "me@laptop"}
	if err := bootstrapSSH(&out, opts, spapi.NewSSHKeysAPI(client), spapi.NewSysUsersAPI(client, spapi.NewTTLCache(60))); err != nil {
		t.Fatal(err)
	}
	if len(writes) != 1 || writes[0] != "/sshkeys/key_A me@laptop" || !strings.Contains(out.String(), `Key "me@laptop" already registered with ServerPilot; renamed`) {
		t.Errorf("writes = %v\n%s", writes, out.String())
	}
}

func TestPrintSummary_VerifyCommandWorksAsPrinted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix executable bits")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "serverpilot-mcp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	summary := func() string {
		var out bytes.Buffer
		printSummary(&out, Options{BinaryPath: bin}, nil)
		return out.String()
	}
	t.Setenv("PATH", t.TempDir())
	if s := summary(); !strings.Contains(s, "Verify with:  "+bin+" doctor") || !strings.Contains(s, `export PATH="`+dir+`:$PATH"`) {
		t.Errorf("not on PATH:\n%s", s)
	}
	t.Setenv("PATH", dir)
	if s := summary(); !strings.Contains(s, "Verify with:  serverpilot-mcp doctor") || strings.Contains(s, "export PATH") {
		t.Errorf("on PATH:\n%s", s)
	}
}

// screen replays the output like a terminal and returns its non-empty lines.
func screen(t *testing.T, out string) []string {
	t.Helper()
	lines, row := []string{""}, 0
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == '\n':
			if row++; row == len(lines) {
				lines = append(lines, "")
			}
		case strings.HasPrefix(out[i:], "\033["):
			end := i + 2 + strings.IndexFunc(out[i+2:], func(r rune) bool { return r >= '@' && r <= '~' })
			switch out[end] {
			case 'F':
				n, err := strconv.Atoi(out[i+2 : end])
				if err != nil {
					t.Fatal(err)
				}
				row = max(0, row-n)
			case 'J':
				lines = append(lines[:row:row], "")
			case 'm': // color
			default:
				t.Fatalf("unexpected escape sequence %q", out[i:end+1])
			}
			i = end
		default:
			lines[row] += out[i : i+1]
		}
	}
	return slices.DeleteFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "" })
}

func TestKeyProgress_RedrawsInPlace(t *testing.T) {
	var out bytes.Buffer
	fmt.Fprintln(&out, "before")
	p := newKeyProgress(&out, 5)
	p.live = true
	for range 5 {
		p.advance()
	}
	if got := screen(t, out.String()); len(got) != 3 || got[0] != "before" || !strings.HasPrefix(got[1], "  "+spinnerFrames[0]+" Registering SSH keys...") || !strings.Contains(got[2], "100%") {
		t.Errorf("while running:\n%s", strings.Join(got, "\n"))
	}
	p.start()
	p.finish("done")
	if got := screen(t, out.String()); !slices.Equal(got, []string{"before", "done"}) {
		t.Errorf("afterwards:\n%s", strings.Join(got, "\n"))
	}
}

// Logs and pipes cannot redraw, so every frame would be a new line.
func TestKeyProgress_NoAnimationOutsideATerminal(t *testing.T) {
	var out bytes.Buffer
	p := newKeyProgress(&out, 2)
	p.start()
	p.advance()
	p.advance()
	p.finish("done")
	if out.String() != "  Registering SSH keys...\ndone\n" {
		t.Errorf("got %q", out.String())
	}
}
