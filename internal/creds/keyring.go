package creds

import (
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/99designs/keyring"
)

// keyLogin holds an account's whole login as JSON.
const keyLogin = "login"

type keyringStore struct {
	r keyring.Keyring
	// combined stores a login as one item. Used on macOS, where each item can
	// cost the person a permission dialog of its own; v2.4.2 and earlier had
	// one item per attribute, as the other systems still do.
	combined bool
}

// openKeyring opens an OS-native keychain. Restricts to backends that don't
// prompt for a passphrase: macOS Keychain, Windows Credential Manager,
// Linux Secret Service. Returns an error on systems where none are present
// (headless Linux, Docker without a host bridge, WSL minimal).
func openKeyring() (Store, error) {
	r, err := keyring.Open(keyring.Config{
		ServiceName: ServiceName,
		AllowedBackends: []keyring.BackendType{
			keyring.KeychainBackend,
			keyring.WinCredBackend,
			keyring.SecretServiceBackend,
		},
		KeychainTrustApplication:       true,
		KeychainAccessibleWhenUnlocked: true,
	})
	if err != nil {
		return nil, err
	}
	// Probe: a working backend should let us List() without error. This
	// surfaces "no D-Bus session" failures here instead of on first Set().
	if _, err := r.Keys(); err != nil {
		return nil, err
	}
	return &keyringStore{r: r, combined: runtime.GOOS == "darwin"}, nil
}

func (k *keyringStore) get(key string) (string, error) {
	item, err := k.r.Get(key)
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			// The macOS backend says "not found" for every failed read.
			if keys, err := k.r.Keys(); err == nil && slices.Contains(keys, key) {
				return "", ErrAccessDenied
			}
			return "", ErrNotFound
		}
		return "", err
	}
	return string(item.Data), nil
}

func (k *keyringStore) set(key, value string) error {
	return k.r.Set(keyring.Item{
		Key:         key,
		Data:        []byte(value),
		Label:       ServiceName + "/" + key,
		Description: "ServerPilot MCP credential",
	})
}

func (k *keyringStore) remove(key string) error {
	err := k.r.Remove(key)
	if errors.Is(err, keyring.ErrKeyNotFound) {
		return nil
	}
	return err
}

func (k *keyringStore) Login(account string) (Login, error) {
	if k.combined {
		l, err := k.combinedLogin(account)
		if !errors.Is(err, ErrNotFound) {
			return l, err
		}
	}
	id, err := k.get(accountKey(account, KeyClientID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Login{}, err
	}
	key, err := k.get(accountKey(account, KeyAPIKey))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Login{}, err
	}
	l := Login{ClientID: id, APIKey: key}
	if l == (Login{}) {
		return l, ErrNotFound
	}
	if k.combined {
		k.combine(account, l)
	}
	return l, nil
}

func (k *keyringStore) combinedLogin(account string) (l Login, err error) {
	v, err := k.get(accountKey(account, keyLogin))
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal([]byte(v), &l); err != nil {
		// Without err, which could quote the value.
		return Login{}, errors.New("the saved ServerPilot login is damaged; run `serverpilot-mcp setup` again")
	}
	return l, nil
}

// combine replaces the separate items of earlier versions. They stay if the
// new one cannot be read back, and then remain in use.
func (k *keyringStore) combine(account string, l Login) {
	if err := k.setCombined(account, l); err != nil {
		return
	}
	if got, err := k.combinedLogin(account); err != nil || got != l {
		_ = k.remove(accountKey(account, keyLogin))
		return
	}
	_ = k.removeSeparate(account)
}

func (k *keyringStore) setCombined(account string, l Login) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return k.set(accountKey(account, keyLogin), string(b))
}

func (k *keyringStore) removeSeparate(account string) error {
	return errors.Join(k.remove(accountKey(account, KeyClientID)), k.remove(accountKey(account, KeyAPIKey)))
}

func (k *keyringStore) SetLogin(account string, l Login) error {
	if k.combined {
		if err := k.setCombined(account, l); err != nil {
			return err
		}
		_ = k.removeSeparate(account) // outdated now, and no longer read
		return nil
	}
	if err := k.set(accountKey(account, KeyClientID), l.ClientID); err != nil {
		return err
	}
	return k.set(accountKey(account, KeyAPIKey), l.APIKey)
}

func (k *keyringStore) DeleteLogin(account string) error {
	err := k.removeSeparate(account)
	if k.combined {
		err = errors.Join(err, k.remove(accountKey(account, keyLogin)))
	}
	return err
}

func (k *keyringStore) Accounts() ([]string, error) {
	keys, err := k.r.Keys()
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	hasLegacy := false
	for _, key := range keys {
		if key == KeyClientID || key == KeyAPIKey || key == keyLogin {
			hasLegacy = true
			continue
		}
		idx := strings.LastIndex(key, ":")
		if idx < 1 {
			continue
		}
		attr := key[idx+1:]
		if attr != KeyClientID && attr != KeyAPIKey && attr != keyLogin {
			continue
		}
		seen[key[:idx]] = struct{}{}
	}
	out := make([]string, 0, len(seen)+1)
	if hasLegacy {
		out = append(out, LegacyAccount)
	}
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func (k *keyringStore) Backend() Source { return SourceKeyring }
