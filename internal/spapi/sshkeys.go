package spapi

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// SSHKeysAPI wraps the /sshkeys and per-sysuser SSH-key endpoints.
// No caching — keys change too often for it to be useful.
type SSHKeysAPI struct {
	client *Client
}

func NewSSHKeysAPI(client *Client) *SSHKeysAPI {
	return &SSHKeysAPI{client: client}
}

func (s *SSHKeysAPI) List() ([]SPSSHKey, error) {
	var resp spListResponse[SPSSHKey]
	if err := s.client.Get("/sshkeys", &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

func (s *SSHKeysAPI) Create(name, publicKey string) (*SPSSHKey, error) {
	var resp spSingleResponse[SPSSHKey]
	body := map[string]any{"name": name, "public_key": publicKey}
	if err := s.client.Post("/sshkeys", body, &resp); err != nil {
		return nil, err
	}
	return &resp.Data, nil
}

func (s *SSHKeysAPI) Delete(id string) error {
	return s.client.Delete("/sshkeys/"+id, nil)
}

func (s *SSHKeysAPI) AddToSysUser(sshKeyID, sysUserID string) error {
	return s.client.Post("/sysusers/"+sysUserID+"/sshkeys",
		map[string]any{"sshkey_id": sshKeyID}, nil)
}

func (s *SSHKeysAPI) RemoveFromSysUser(sshKeyID, sysUserID string) error {
	return s.client.Delete("/sysusers/"+sysUserID+"/sshkeys/"+sshKeyID, nil)
}

func (s *SSHKeysAPI) ListForSysUser(sysUserID string) ([]SPSSHKey, error) {
	var resp spListResponse[SPSSHKey]
	if err := s.client.Get("/sysusers/"+sysUserID+"/sshkeys", &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// Get returns one key with the system users it is assigned to.
func (s *SSHKeysAPI) Get(id string) (*SPSSHKeyDetail, error) {
	var resp spSingleResponse[SPSSHKeyDetail]
	if err := s.client.Get("/sshkeys/"+id, &resp); err != nil {
		return nil, err
	}
	return &resp.Data, nil
}

// FindByFingerprint returns the registered key with this SHA-256 fingerprint,
// or nil. Never match by name: names are only labels, and earlier versions gave
// everyone the same one, so a name can lead to a coworker's key.
func (s *SSHKeysAPI) FindByFingerprint(fingerprint string) (*SPSSHKey, error) {
	keys, err := s.List()
	if err != nil {
		return nil, err
	}
	return matchFingerprint(keys, fingerprint), nil
}

func (s *SSHKeysAPI) Rename(id, name string) error {
	return s.client.Post("/sshkeys/"+id, map[string]any{"name": name}, nil)
}

// Registration says what EnsureRegistered did. Its text fits after `Key "x" `.
type Registration string

const (
	KeyRegistered Registration = "registered with ServerPilot"
	KeyRenamed    Registration = "already registered with ServerPilot; renamed to identify this computer"
	KeyUnchanged  Registration = "already registered with ServerPilot"
)

// EnsureRegistered returns the registered key with this fingerprint, creating
// it if there is none. If name already belongs to a different key, ours gets
// part of its fingerprint as a suffix.
//
// A key still named after one of oldNames (the defaults of earlier versions)
// is renamed to name. Any other name was chosen by someone and is kept.
func (s *SSHKeysAPI) EnsureRegistered(name string, oldNames []string, publicKey, fingerprint string) (*SPSSHKey, Registration, error) {
	keys, err := s.List()
	if err != nil {
		return nil, "", err
	}
	mine := matchFingerprint(keys, fingerprint)
	if mine != nil && (!hasOldName(mine.Name, oldNames, fingerprint) || hasOldName(mine.Name, []string{name}, fingerprint)) {
		return mine, KeyUnchanged, nil
	}
	if nameTaken(keys, name) {
		name = uniqueKeyName(name, fingerprint)
		// The suffix comes from our own fingerprint, so this should be our
		// key. Stop rather than add another key on every run.
		if nameTaken(keys, name) {
			if mine != nil {
				return mine, KeyUnchanged, nil
			}
			return nil, "", fmt.Errorf("SSH key %q is already registered with ServerPilot, but its fingerprint is not %s; delete it in ServerPilot and retry", name, fingerprint)
		}
	}
	if mine != nil {
		// The name is only a label: keep the old one if renaming fails.
		if err := s.Rename(mine.ID, name); err != nil {
			slog.Warn("could not rename SSH key in ServerPilot", "key", mine.Name, "err", err)
			return mine, KeyUnchanged, nil
		}
		mine.Name = name
		return mine, KeyRenamed, nil
	}
	key, err := s.Create(name, publicKey)
	if err != nil {
		return nil, "", err
	}
	return key, KeyRegistered, nil
}

func hasOldName(name string, oldNames []string, fingerprint string) bool {
	return slices.ContainsFunc(oldNames, func(old string) bool {
		return name == old || name == uniqueKeyName(old, fingerprint)
	})
}

func matchFingerprint(keys []SPSSHKey, fingerprint string) *SPSSHKey {
	want := normalizeFingerprint(fingerprint)
	if want == "" {
		return nil
	}
	for i := range keys {
		if normalizeFingerprint(keys[i].SHA256Fingerprint) == want {
			return &keys[i]
		}
	}
	return nil
}

func normalizeFingerprint(fp string) string {
	return strings.TrimRight(strings.TrimPrefix(strings.TrimSpace(fp), "SHA256:"), "=")
}

func nameTaken(keys []SPSSHKey, name string) bool {
	return slices.ContainsFunc(keys, func(k SPSSHKey) bool { return k.Name == name })
}

// maxKeyNameLen is ServerPilot's limit on SSH key names.
const maxKeyNameLen = 50

func uniqueKeyName(name, fingerprint string) string {
	suffix := "-" + strings.NewReplacer("/", "", "+", "").Replace(normalizeFingerprint(fingerprint))
	suffix = suffix[:min(len(suffix), 9)]
	return name[:min(len(name), maxKeyNameLen-len(suffix))] + suffix
}
