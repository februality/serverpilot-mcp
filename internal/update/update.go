// Package update checks GitHub for a newer release and replaces the running
// binary with it. Nothing here installs anything on its own: Install is only
// called by the `update` command. The binary has SSH access to every site on
// the account, so a person decides when it changes.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/februality/serverpilot-mcp/internal/config"
)

const (
	repo       = "februality/serverpilot-mcp"
	binaryName = "serverpilot-mcp"

	// OptOutEnv disables the automatic check (not the update command).
	OptOutEnv = "SP_NO_UPDATE_CHECK"

	// CheckInterval is how long a check result is reused, and how often the
	// MCP server may mention an update.
	CheckInterval = 24 * time.Hour

	maxArchiveBytes = 200 << 20
	maxTextBytes    = 1 << 20
)

// Updater knows the installed version and where releases live.
type Updater struct {
	Current string
	// SourceBuild is true for binaries not built by the release workflow.
	// They are never offered an update: replacing one would discard local work.
	SourceBuild bool
	// BeforeReplace, if set, runs once the new version is verified, right
	// before it replaces the installed one.
	BeforeReplace func()

	latestURL, downloadURL string
	statePath              string // "" if there is no user cache directory
	goos, goarch           string
	probe                  func(path string) (version string, err error)
	now                    func() time.Time

	mu        sync.Mutex
	claimedAt time.Time
}

// New returns an Updater for the running binary.
func New(current string, sourceBuild bool) *Updater {
	u := &Updater{
		Current:     current,
		SourceBuild: sourceBuild,
		latestURL:   "https://api.github.com/repos/" + repo + "/releases/latest",
		downloadURL: "https://github.com/" + repo + "/releases/download",
		goos:        runtime.GOOS,
		goarch:      runtime.GOARCH,
		probe:       probeVersion,
	}
	if dir, err := os.UserCacheDir(); err == nil {
		u.statePath = filepath.Join(dir, binaryName, "update.json")
	}
	return u
}

func (u *Updater) time() time.Time {
	if u.now != nil {
		return u.now()
	}
	return time.Now()
}

var versionRe = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)

// isNewer compares plain MAJOR.MINOR.PATCH versions; anything else is false.
func isNewer(latest, current string) bool {
	l, c := versionRe.FindStringSubmatch(latest), versionRe.FindStringSubmatch(current)
	if l == nil || c == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(l[i])
		b, _ := strconv.Atoi(c[i])
		if a != b {
			return a > b
		}
	}
	return false
}

// IsNewer reports whether version is newer than the installed one.
func (u *Updater) IsNewer(version string) bool { return isNewer(version, u.Current) }

// Latest asks GitHub for the latest release version (without the "v").
func (u *Updater) Latest(ctx context.Context) (string, error) {
	body, err := fetch(ctx, u.latestURL, maxTextBytes)
	if err != nil {
		return "", fmt.Errorf("look up the latest release: %w", err)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &rel); err != nil {
		return "", fmt.Errorf("look up the latest release: %w", err)
	}
	// The tag becomes part of a URL, so accept nothing but a version.
	if !versionRe.MatchString(rel.TagName) {
		return "", fmt.Errorf("look up the latest release: unexpected tag %q", rel.TagName)
	}
	return strings.TrimPrefix(rel.TagName, "v"), nil
}

type state struct {
	CheckedAt  time.Time `json:"checkedAt"`
	Latest     string    `json:"latest"`
	NotifiedAt time.Time `json:"notifiedAt"`
}

func (u *Updater) loadState() (s state) {
	if b, err := os.ReadFile(u.statePath); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func (u *Updater) saveState(s state) {
	if u.statePath == "" {
		return
	}
	b, _ := json.Marshal(s)
	err := os.MkdirAll(filepath.Dir(u.statePath), 0o700)
	if err == nil {
		// Several MCP processes share this file; rename keeps it whole.
		tmp := fmt.Sprintf("%s.%d.tmp", u.statePath, os.Getpid())
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			if err = os.Rename(tmp, u.statePath); err != nil {
				_ = os.Remove(tmp)
			}
		}
	}
	if err != nil {
		slog.Debug("save update state", "err", err)
	}
}

// fresh reports whether t is less than maxAge ago (and not in the future, as
// after a clock change).
func (u *Updater) fresh(t time.Time, maxAge time.Duration) bool {
	age := u.time().Sub(t)
	return age >= 0 && age < maxAge
}

// Available returns the newest version if it is newer than the installed one,
// else "". It asks GitHub only if the last check is older than maxAge. Being
// offline is normal, so failures are logged at debug level and return "".
func (u *Updater) Available(ctx context.Context, maxAge time.Duration) string {
	if u.SourceBuild || config.IsTrueEnv(os.Getenv(OptOutEnv)) {
		return ""
	}
	s := u.loadState()
	if !u.fresh(s.CheckedAt, maxAge) {
		latest, err := u.Latest(ctx)
		if err != nil {
			slog.Debug("update check failed", "err", err)
			return ""
		}
		s = u.loadState() // another process may have written it meanwhile
		s.CheckedAt, s.Latest = u.time(), latest
		u.saveState(s)
	}
	if !u.IsNewer(s.Latest) {
		return ""
	}
	return s.Latest
}

// ClaimNotice reports whether the caller should mention the update now, and
// records that it did: once per CheckInterval across all processes.
func (u *Updater) ClaimNotice() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fresh(u.claimedAt, CheckInterval) {
		return false
	}
	s := u.loadState()
	if u.fresh(s.NotifiedAt, CheckInterval) {
		u.claimedAt = s.NotifiedAt
		return false
	}
	u.claimedAt = u.time()
	s.NotifiedAt = u.claimedAt
	u.saveState(s)
	return true
}

// Install downloads version, verifies it against the release's checksums.txt,
// runs it once to check that it works here, and only then replaces the binary
// at path. On any error the installed binary is left as it was.
func (u *Updater) Install(ctx context.Context, version, path string) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	// Create the temp file first: it must be in the same directory for the
	// final rename, and it shows missing permissions before the download.
	pattern := "." + binaryName + "-*"
	if u.goos == "windows" {
		pattern += ".exe" // Windows won't run it otherwise
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			hint := "run this again from an administrator terminal"
			if u.goos != "windows" {
				hint = fmt.Sprintf("run: sudo %q update", path)
			}
			return fmt.Errorf("no permission to replace %s; %s", path, hint)
		}
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op once renamed
	defer func() { _ = tmp.Close() }()

	bin, err := u.download(ctx, version)
	if err != nil {
		return err
	}
	if _, err := tmp.Write(bin); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	got, err := u.probe(tmp.Name())
	if err != nil {
		return fmt.Errorf("the downloaded version does not run on this computer: %w", err)
	}
	if got != version {
		return fmt.Errorf("the downloaded binary reports version %q, expected %s", got, version)
	}
	if u.BeforeReplace != nil {
		u.BeforeReplace()
	}
	return replaceFile(tmp.Name(), path)
}

func probeVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version", "--short").Output()
	return strings.TrimSpace(string(out)), err
}

// download returns the verified binary from the release archive.
func (u *Updater) download(ctx context.Context, version string) ([]byte, error) {
	ext := "tar.gz"
	if u.goos == "windows" {
		ext = "zip"
	}
	archive := fmt.Sprintf("%s_%s_%s.%s", binaryName, u.goos, u.goarch, ext)
	base := u.downloadURL + "/v" + version + "/"

	sums, err := fetch(ctx, base+"checksums.txt", maxTextBytes)
	if err != nil {
		return nil, fmt.Errorf("download checksums: %w", err)
	}
	want := ""
	for line := range strings.Lines(string(sums)) {
		if f := strings.Fields(line); len(f) == 2 && f[1] == archive {
			want = f[0]
		}
	}
	if want == "" {
		return nil, fmt.Errorf("no checksum for %s in release v%s", archive, version)
	}
	body, err := fetch(ctx, base+archive, maxArchiveBytes)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", archive, err)
	}
	sum := sha256.Sum256(body)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want) {
		return nil, fmt.Errorf("checksum mismatch for %s (expected %s, got %s)", archive, want, got)
	}
	if ext == "zip" {
		return unzip(body, binaryName+".exe")
	}
	return untar(body, binaryName)
}

func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", binaryName)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned %s", req.URL.Host, resp.Status)
	}
	return readLimited(resp.Body, limit)
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("larger than the %d MB limit", limit>>20)
	}
	return b, err
}

func untar(archive []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s not found in the release archive", name)
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && h.Name == name {
			return readLimited(tr, maxArchiveBytes)
		}
	}
}

func unzip(archive []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.Name == name {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer func() { _ = r.Close() }()
			return readLimited(r, maxArchiveBytes)
		}
	}
	return nil, fmt.Errorf("%s not found in the release archive", name)
}
