package creds

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/99designs/keyring"
)

// fakeKeychain stands in for the OS keychain. unreadable behaves like macOS
// when another binary owns the item: it is listed, but Get says "not found".
type fakeKeychain struct {
	keyring.Keyring
	setErr, removeErr error
	unreadable        bool
}

func (f *fakeKeychain) Set(i keyring.Item) error {
	if f.setErr != nil {
		return f.setErr
	}
	return f.Keyring.Set(i)
}

func (f *fakeKeychain) Get(k string) (keyring.Item, error) {
	if f.unreadable {
		return keyring.Item{}, keyring.ErrKeyNotFound
	}
	return f.Keyring.Get(k)
}

func (f *fakeKeychain) Remove(k string) error {
	if f.removeErr != nil {
		return f.removeErr
	}
	return f.Keyring.Remove(k)
}

// useFakeKeychain points Open at a fake keychain and an empty config dir.
func useFakeKeychain(t *testing.T, macOS bool) (*fakeKeychain, *FileStore) {
	t.Helper()
	t.Setenv("SERVERPILOT_CLIENT_ID", "")
	t.Setenv("SERVERPILOT_API_KEY", "")
	kc := &fakeKeychain{Keyring: keyring.NewArrayKeyring(nil)}
	file := &FileStore{path: filepath.Join(t.TempDir(), "credentials.json")}
	oldKeychain, oldFile, oldMoves := openKeychain, openFile, fileMovesToKeychain
	t.Cleanup(func() { openKeychain, openFile, fileMovesToKeychain = oldKeychain, oldFile, oldMoves })
	openKeychain = func() (Store, error) { return &keyringStore{r: kc}, nil }
	openFile = func() (*FileStore, error) { return file, nil }
	fileMovesToKeychain = macOS
	return kc, file
}

func saveToFile(t *testing.T, f *FileStore, account, id, key string) {
	t.Helper()
	if err := saveTo(f, account, id, key); err != nil {
		t.Fatal(err)
	}
}

func wantCreds(t *testing.T, account, id, key string, source Source) {
	t.Helper()
	r, err := ResolveAPICredentialsFor(account)
	if err != nil {
		t.Fatal(err)
	}
	if r.ClientID != id || r.APIKey != key || r.Source != source {
		t.Errorf("account %q: got %+v, want %s/%s from %s", account, r, id, key, source)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func TestOpen_MovesFileToKeychain(t *testing.T) {
	kc, file := useFakeKeychain(t, true)
	// The file was written by the version in use until now, so it wins over
	// an older keychain entry.
	_ = kc.Set(keyring.Item{Key: KeyClientID, Data: []byte("stale")})
	saveToFile(t, file, "", "cid", "key")
	saveToFile(t, file, "acme", "acme_cid", "acme_key")

	wantCreds(t, "", "cid", "key", SourceKeyring)
	wantCreds(t, "acme", "acme_cid", "acme_key", SourceKeyring)
	if exists(file.path) {
		t.Error("plaintext file still there after the move")
	}
}

func TestOpen_KeepsFileWhenKeychainFails(t *testing.T) {
	for name, breakIt := range map[string]func(*fakeKeychain){
		"cannot write":     func(k *fakeKeychain) { k.setErr = errors.New("locked") },
		"cannot read back": func(k *fakeKeychain) { k.unreadable = true },
	} {
		t.Run(name, func(t *testing.T) {
			kc, file := useFakeKeychain(t, true)
			breakIt(kc)
			saveToFile(t, file, "", "cid", "key")
			wantCreds(t, "", "cid", "key", SourceFile)
			if !exists(file.path) {
				t.Error("file deleted although the keychain does not have the login")
			}
		})
	}
}

// On Linux the same user may alternate between desktop and headless sessions;
// moving the file would break the headless ones.
func TestOpen_LeavesFileAloneElsewhere(t *testing.T) {
	_, file := useFakeKeychain(t, false)
	saveToFile(t, file, "", "cid", "key")
	if _, err := Open(); err != nil || !exists(file.path) {
		t.Errorf("err=%v exists=%v", err, exists(file.path))
	}
}

func TestResolve_UnreadableIsNotTheSameAsMissing(t *testing.T) {
	kc, _ := useFakeKeychain(t, true)
	if r, err := ResolveAPICredentialsFor(""); err != nil || r.Source != SourceNotFound {
		t.Errorf("missing: %+v err=%v", r, err)
	}
	_ = kc.Set(keyring.Item{Key: KeyClientID, Data: []byte("cid")})
	kc.unreadable = true
	if _, err := ResolveAPICredentialsFor(""); !errors.Is(err, ErrAccessDenied) {
		t.Errorf("unreadable: err=%v, want ErrAccessDenied", err)
	}
}

func TestSave(t *testing.T) {
	kc, file := useFakeKeychain(t, true)
	s, err := Save("acme", "cid", "key")
	if err != nil || s.Backend() != SourceKeyring || exists(file.path) {
		t.Fatalf("backend=%v err=%v file=%v", s.Backend(), err, exists(file.path))
	}
	// Over SSH the macOS keychain is locked; setup must still work.
	kc.setErr = errors.New("locked")
	s, err = Save("acme", "cid2", "key2")
	if err != nil || s.Backend() != SourceFile {
		t.Fatalf("locked: backend=%v err=%v", s.Backend(), err)
	}
	wantCreds(t, "acme", "cid2", "key2", SourceFile)
	kc.setErr = nil
	wantCreds(t, "acme", "cid2", "key2", SourceKeyring)
}

func TestSave_NoFileFallbackElsewhere(t *testing.T) {
	kc, file := useFakeKeychain(t, false)
	kc.setErr = errors.New("locked")
	if _, err := Save("", "cid", "key"); err == nil || exists(file.path) {
		t.Errorf("err=%v file=%v", err, exists(file.path))
	}
}

func TestRemove(t *testing.T) {
	kc, _ := useFakeKeychain(t, true)
	if _, err := Save("", "cid", "key"); err != nil {
		t.Fatal(err)
	}
	if _, err := Save("acme", "cid", "key"); err != nil {
		t.Fatal(err)
	}
	if err := Remove("acme"); err != nil {
		t.Fatal(err)
	}
	if accts, _ := ListAccounts(); len(accts) != 1 || accts[0] != "" {
		t.Errorf("accounts = %q", accts)
	}
	kc.removeErr = errors.New("not the owner")
	if err := Remove(""); err == nil {
		t.Error("a failed removal must be reported")
	}
}

func TestReleaseFromKeychain(t *testing.T) {
	kc, file := useFakeKeychain(t, true)
	if released, err := ReleaseFromKeychain(); released || err != nil {
		t.Errorf("nothing stored: released=%v err=%v", released, err)
	}
	if _, err := Save("", "cid", "key"); err != nil {
		t.Fatal(err)
	}
	if _, err := Save("acme", "a", "b"); err != nil {
		t.Fatal(err)
	}
	if released, err := ReleaseFromKeychain(); !released || err != nil {
		t.Fatalf("released=%v err=%v", released, err)
	}
	if keys, _ := kc.Keys(); len(keys) != 0 {
		t.Errorf("still in keychain: %v", keys)
	}
	if v, _ := file.GetFor("acme", KeyAPIKey); v != "b" {
		t.Errorf("file lacks the login: %q", v)
	}
	wantCreds(t, "", "cid", "key", SourceKeyring) // the new version picks it up
	if exists(file.path) {
		t.Error("file left behind")
	}
}

func TestOpen_ParallelStartsMoveTheFileOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the file is only moved, and locked, on macOS")
	}
	kc, file := useFakeKeychain(t, true)
	saveToFile(t, file, "", "cid", "key")
	var busy atomic.Bool
	openKeychain = func() (Store, error) { return &keyringStore{r: &serialKeychain{kc, &busy, t}}, nil }
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if s, err := Open(); err != nil || s.Backend() != SourceKeyring {
				t.Errorf("store=%v err=%v", s, err)
			}
		})
	}
	wg.Wait()
	wantCreds(t, "", "cid", "key", SourceKeyring)
}

// serialKeychain fails the test when two writes overlap.
type serialKeychain struct {
	*fakeKeychain
	busy *atomic.Bool
	t    *testing.T
}

func (s *serialKeychain) Set(i keyring.Item) error {
	if !s.busy.CompareAndSwap(false, true) {
		s.t.Error("parallel keychain writes")
	}
	defer s.busy.Store(false)
	time.Sleep(5 * time.Millisecond)
	return s.fakeKeychain.Set(i)
}

func TestReleaseFromKeychain_ChangesNothingIfUnreadable(t *testing.T) {
	kc, file := useFakeKeychain(t, true)
	if _, err := Save("", "cid", "key"); err != nil {
		t.Fatal(err)
	}
	kc.unreadable = true
	released, err := ReleaseFromKeychain()
	if keys, _ := kc.Keys(); released || err == nil || len(keys) != 2 || exists(file.path) {
		t.Errorf("released=%v err=%v keys=%v file=%v", released, err, keys, exists(file.path))
	}
}
