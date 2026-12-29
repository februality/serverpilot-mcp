package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsNewer(t *testing.T) {
	for _, tc := range []struct {
		latest, current string
		want            bool
	}{
		{"2.4.0", "2.3.0", true},
		{"2.10.0", "2.9.9", true},
		{"3.0.0", "2.9.9", true},
		{"2.3.0", "2.3.0", false},
		{"2.3.0", "2.4.0", false}, // never offer a downgrade
		{"garbage", "2.3.0", false},
		{"2.4.0", "2.3.1-snapshot-abc", false},
	} {
		if got := isNewer(tc.latest, tc.current); got != tc.want {
			t.Errorf("isNewer(%s, %s) = %v", tc.latest, tc.current, got)
		}
	}
}

func tarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		body []byte
	}{{"README.md", []byte("docs")}, {name, content}} {
		_ = tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(f.body)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func zipped(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(name)
	_, _ = w.Write(content)
	_ = zw.Close()
	return buf.Bytes()
}

// fakeRelease serves one release (tag) with one archive and its checksum.
func fakeRelease(t *testing.T, tag, archive string, body []byte, sum string, hits *atomic.Int32) *Updater {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			if hits != nil {
				hits.Add(1)
			}
			fmt.Fprintf(w, `{"tag_name":%q}`, tag)
		case "/dl/" + tag + "/checksums.txt":
			fmt.Fprintf(w, "%s  other.tar.gz\n%s  %s\n", strings.Repeat("0", 64), sum, archive)
		case "/dl/" + tag + "/" + archive:
			_, _ = w.Write(body)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return &Updater{
		Current: "2.3.0", latestURL: srv.URL + "/latest", downloadURL: srv.URL + "/dl",
		statePath: filepath.Join(t.TempDir(), "sub", "update.json"), goos: "linux", goarch: "amd64",
		probe: func(string) (string, error) { return strings.TrimPrefix(tag, "v"), nil },
	}
}

func sha(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func TestInstall(t *testing.T) {
	const linux, windows = "serverpilot-mcp_linux_amd64.tar.gz", "serverpilot-mcp_windows_amd64.zip"
	good := tarGz(t, "serverpilot-mcp", []byte("new binary"))
	goodZip := zipped(t, "serverpilot-mcp.exe", []byte("new binary"))
	noBinary := tarGz(t, "something-else", []byte("x"))
	for _, tc := range []struct {
		name, goos, archive string
		body                []byte
		sum                 string
		probe               func(string) (string, error)
		wantErr             string
	}{
		{"tar.gz", "linux", linux, good, sha(good), nil, ""},
		{"zip", "windows", windows, goodZip, sha(goodZip), nil, ""},
		{"tampered archive", "linux", linux, good, sha([]byte("x")), nil, "checksum"},
		{"no checksum entry", "linux", "unlisted.tar.gz", good, sha(good), nil, "checksum"},
		{"archive without the binary", "linux", linux, noBinary, sha(noBinary), nil, "not found"},
		{"binary does not run here", "linux", linux, good, sha(good), func(string) (string, error) { return "", errors.New("exec format error") }, "exec format"},
		{"binary is another version", "linux", linux, good, sha(good), func(string) (string, error) { return "1.0.0", nil }, "1.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := fakeRelease(t, "v2.4.0", tc.archive, tc.body, tc.sum, nil)
			u.goos = tc.goos
			if tc.probe != nil {
				u.probe = tc.probe
			}
			dir := t.TempDir()
			target := filepath.Join(dir, "serverpilot-mcp")
			if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
				t.Fatal(err)
			}
			called := ""
			u.BeforeReplace = func() { b, _ := os.ReadFile(target); called += string(b) }
			err := u.Install(context.Background(), "2.4.0", target)
			want := "new binary"
			if wantCalled := map[bool]string{true: "old binary"}[tc.wantErr == ""]; called != wantCalled {
				t.Errorf("BeforeReplace saw %q, want %q", called, wantCalled)
			}
			if tc.wantErr != "" {
				want = "old binary"
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("err = %v, want %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(target); string(got) != want {
				t.Errorf("installed file = %q, want %q", got, want)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".serverpilot-mcp-*")); len(left) != 0 {
				t.Errorf("temp files left behind: %v", left)
			}
		})
	}
}

func TestInstall_FollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	body := tarGz(t, "serverpilot-mcp", []byte("new binary"))
	u := fakeRelease(t, "v2.4.0", "serverpilot-mcp_linux_amd64.tar.gz", body, sha(body), nil)
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	_ = os.WriteFile(target, []byte("old"), 0o755)
	_ = os.Symlink(target, link)
	if err := u.Install(context.Background(), "2.4.0", link); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Lstat(link)
	if got, _ := os.ReadFile(target); string(got) != "new binary" || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("target=%q link mode=%v", got, fi.Mode())
	}
}

func TestInstall_NoPermissionSaysWhatToRun(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs enforced Unix permissions")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "serverpilot-mcp")
	_ = os.WriteFile(target, []byte("old"), 0o755)
	_ = os.Chmod(dir, 0o555)
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	err := fakeRelease(t, "v2.4.0", "a", nil, "", nil).Install(context.Background(), "2.4.0", target)
	if err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Errorf("err = %v", err)
	}
}

func TestLatest_RejectsUnexpectedTag(t *testing.T) {
	for _, tag := range []string{"../../evil", "v2.4", "v2.4.0-rc1", ""} {
		if v, err := fakeRelease(t, tag, "a", nil, "", nil).Latest(context.Background()); err == nil {
			t.Errorf("tag %q accepted as %q", tag, v)
		}
	}
}

func TestAvailable_CachesForADay(t *testing.T) {
	var hits atomic.Int32
	u := fakeRelease(t, "v2.4.0", "a", nil, "", &hits)
	now := time.Now()
	u.now = func() time.Time { return now }
	check := func(maxAge time.Duration, wantHits int32) {
		t.Helper()
		if v := u.Available(context.Background(), maxAge); v != "2.4.0" || hits.Load() != wantHits {
			t.Errorf("available=%q hits=%d, want 2.4.0 and %d", v, hits.Load(), wantHits)
		}
	}
	check(CheckInterval, 1)
	check(CheckInterval, 1)
	check(0, 2) // doctor always asks
	now = now.Add(CheckInterval + time.Minute)
	check(CheckInterval, 3)
	u.Current = "2.4.0"
	if v := u.Available(context.Background(), CheckInterval); v != "" {
		t.Errorf("up to date, but offered %q", v)
	}
}

func TestAvailable_OptOutAndSourceBuildsNeverConnect(t *testing.T) {
	var hits atomic.Int32
	u := fakeRelease(t, "v2.4.0", "a", nil, "", &hits)
	u.SourceBuild = true
	if v := u.Available(context.Background(), 0); v != "" {
		t.Errorf("source build offered %q", v)
	}
	u.SourceBuild = false
	t.Setenv("SP_NO_UPDATE_CHECK", "1")
	if v := u.Available(context.Background(), 0); v != "" || hits.Load() != 0 {
		t.Errorf("opted out, but offered %q with %d requests", v, hits.Load())
	}
}

func TestClaimNotice_OncePerDayAcrossProcesses(t *testing.T) {
	a := fakeRelease(t, "v2.4.0", "a", nil, "", nil)
	now := time.Now()
	a.now = func() time.Time { return now }
	b := fakeRelease(t, "v2.4.0", "a", nil, "", nil) // another MCP process
	b.now, b.statePath = a.now, a.statePath
	if !a.ClaimNotice() || a.ClaimNotice() || b.ClaimNotice() {
		t.Error("want exactly one notice per day")
	}
	now = now.Add(CheckInterval + time.Minute)
	if !b.ClaimNotice() || a.ClaimNotice() {
		t.Error("want one more notice the next day")
	}
	// If state can't be saved, a process must still not repeat itself.
	c := fakeRelease(t, "v2.4.0", "a", nil, "", nil)
	c.statePath = filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(c.statePath, nil, 0o600)
	c.statePath = filepath.Join(c.statePath, "update.json")
	if !c.ClaimNotice() || c.ClaimNotice() {
		t.Error("unwritable state: want one notice per process")
	}
}
