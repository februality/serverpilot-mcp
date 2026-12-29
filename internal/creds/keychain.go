package creds

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"time"
)

// macOS ties each keychain item to the binary that created it. Another binary,
// including a newer version of this one, needs the person's permission to read
// the item and cannot delete it. Two things follow:
//
//   - ReleaseFromKeychain lets `update` hand the login to the new version
//     without a prompt. It must run while this binary is still in place.
//   - The keychain can refuse us (also in SSH sessions, where it is locked), so
//     the file stays in use until the keychain provably has the login.
//
// Mac releases before v2.4.2 were built without keychain support and kept the
// login in the file; Open moves it.

// Replaced in tests.
var (
	openKeychain        = openKeyring
	openFile            = defaultFileStore
	fileMovesToKeychain = runtime.GOOS == "darwin"
)

// lockWait is short because the holder may be waiting for the person to answer
// a macOS permission dialog.
const lockWait = 5 * time.Second

var attrs = []string{KeyClientID, KeyAPIKey}

// Open returns the best available Store for this environment: the OS keychain,
// or FileStore on systems without one.
func Open() (Store, error) {
	file, fileErr := openFile()
	keychain, err := openKeychain()
	if err != nil {
		return file, fileErr
	}
	if fileMovesToKeychain && fileErr == nil && !moveToKeychain(file, keychain) {
		return file, nil
	}
	return keychain, nil
}

// moveToKeychain reports whether the keychain can be used from now on. False
// means the file still holds logins that could not be moved.
func moveToKeychain(file *FileStore, keychain Store) bool {
	accounts, err := file.Accounts()
	if err != nil {
		slog.Warn("ignoring unreadable credentials file", "err", err)
		return true
	}
	if len(accounts) == 0 {
		return true
	}
	if os.Geteuid() == 0 {
		return false // under sudo the file is the user's, but the keychain is not
	}
	// AI tools start several servers at once, and parallel keychain writes
	// fail. Whoever waited here usually finds the file gone afterwards.
	unlock, err := lockFile(file.path, lockWait)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		slog.Warn("could not lock the credentials file, so it stays in use for now", "path", file.path, "err", err)
		return false
	}
	defer unlock()
	if accounts, err = file.Accounts(); err != nil || len(accounts) == 0 {
		return err == nil
	}
	if err := copyAccounts(file, keychain, accounts); err != nil {
		slog.Warn("keeping credentials in a file, the keychain is not available", "path", file.path, "err", err)
		return false
	}
	if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
		slog.Warn("could not delete the credentials file, so it stays in use", "path", file.path, "err", err)
		return false
	}
	return true
}

// copyAccounts copies the logins and reads each one back.
func copyAccounts(from, to Store, accounts []string) error {
	for _, account := range accounts {
		for _, attr := range attrs {
			v, err := from.GetFor(account, attr)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if err := setChecked(to, account, attr, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// setChecked reads the value back: macOS lets us overwrite another binary's
// item, but then not read it.
func setChecked(s Store, account, attr, value string) error {
	if err := s.SetFor(account, attr, value); err != nil {
		return err
	}
	got, err := s.GetFor(account, attr)
	if err != nil {
		return err
	}
	if got != value {
		return fmt.Errorf("%s was not stored correctly", attr)
	}
	return nil
}

func saveTo(s Store, account, clientID, apiKey string) error {
	if err := setChecked(s, account, KeyClientID, clientID); err != nil {
		return fmt.Errorf("store client ID: %w", err)
	}
	if err := setChecked(s, account, KeyAPIKey, apiKey); err != nil {
		return fmt.Errorf("store API key: %w", err)
	}
	return nil
}

// Save stores an account's login and returns the store that holds it. On macOS
// that is the file if the keychain refuses; Open moves it later.
func Save(account, clientID, apiKey string) (Store, error) {
	store, err := Open()
	if err != nil {
		return nil, fmt.Errorf("open credentials store: %w", err)
	}
	err = saveTo(store, account, clientID, apiKey)
	if err == nil || !fileMovesToKeychain || store.Backend() != SourceKeyring {
		return store, err
	}
	file, fileErr := openFile()
	if fileErr != nil {
		return nil, err
	}
	return file, saveTo(file, account, clientID, apiKey)
}

// Remove deletes an account's stored login.
func Remove(account string) error {
	store, err := Open()
	if err != nil {
		return err
	}
	var errs []error
	for _, attr := range attrs {
		errs = append(errs, store.DeleteFor(account, attr))
	}
	if err := errors.Join(errs...); err != nil {
		if store.Backend() == SourceKeyring {
			return fmt.Errorf("the keychain refused to delete the login (%w); delete the %q entries yourself, on macOS in the Keychain Access app", err, ServiceName)
		}
		return err
	}
	return nil
}

// ReleaseFromKeychain moves all logins from the macOS keychain to the file, so
// that the next version can store them as its own when it first calls Open (as
// does this version, if the update fails). It reports whether they were moved;
// if not, nothing has changed.
func ReleaseFromKeychain() (bool, error) {
	if !fileMovesToKeychain || os.Geteuid() == 0 {
		return false, nil
	}
	store, err := Open()
	if err != nil || store.Backend() != SourceKeyring {
		return false, err
	}
	accounts, err := store.Accounts()
	if err != nil || len(accounts) == 0 {
		return false, err
	}
	file, err := openFile()
	if err != nil {
		return false, err
	}
	if err := copyAccounts(store, file, accounts); err != nil {
		_ = os.Remove(file.path) // Open left it empty, so this is only our copy
		return false, err
	}
	var errs []error
	for _, account := range accounts {
		for _, attr := range attrs {
			errs = append(errs, store.DeleteFor(account, attr))
		}
	}
	return true, errors.Join(errs...)
}
