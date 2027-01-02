package clients

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	toml "github.com/pelletier/go-toml/v2"
)

// ErrMalformedTOML is returned when an existing TOML config file fails to parse.
var ErrMalformedTOML = errors.New("existing TOML config is malformed; refusing to patch")

// tomlPatcher patches a TOML config at a specific top-level table path.
//
// Caveat: pelletier/go-toml/v2 does not preserve comments or original
// formatting on round-trip, so a patch that changes the entry rewrites
// ~/.codex/config.toml without its comments. A patch that would not change
// the entry is detected before writing and leaves the file untouched.
type tomlPatcher struct {
	configPath string
	tablePath  []string // e.g. ["mcp_servers", "serverpilot"]
}

func (p tomlPatcher) patch(entry any, dryRun bool) (bool, string, error) {
	original, err := readOrEmpty(p.configPath)
	if err != nil {
		return false, "", err
	}

	root := map[string]any{}
	if len(bytes.TrimSpace(original)) > 0 {
		if err := toml.Unmarshal(original, &root); err != nil {
			return false, "", fmt.Errorf("%w: %s: %v", ErrMalformedTOML, p.configPath, err)
		}
	}

	// Normalize the existing config through the same marshal used for the
	// result, so a no-op patch detects "unchanged" even when the user file
	// used different formatting (comments, quoting, key order) — matching
	// the JSON patcher. Comparing against the raw bytes instead would
	// rewrite (and strip comments from) a config that already contains
	// exactly the entry being written.
	normalized, err := toml.Marshal(root)
	if err != nil {
		return false, "", err
	}

	setNested(root, p.tablePath, entry)

	updated, err := toml.Marshal(root)
	if err != nil {
		return false, "", err
	}

	if bytes.Equal(bytes.TrimSpace(normalized), bytes.TrimSpace(updated)) {
		return false, "", nil
	}
	if dryRun {
		return true, simpleDiff(original, updated), nil
	}
	if err := atomicWrite(p.configPath, updated, 0o600); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// currentEnv reads the entry's [env] sub-table at tablePath+["env"]. Returns
// nil when the file or entry is absent. Refuses on malformed TOML.
func (p tomlPatcher) currentEnv() (map[string]string, error) {
	original, err := os.ReadFile(p.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(original)) == 0 {
		return nil, nil
	}
	root := map[string]any{}
	if err := toml.Unmarshal(original, &root); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrMalformedTOML, p.configPath, err)
	}
	cur := root
	for _, key := range p.tablePath {
		next, ok := cur[key].(map[string]any)
		if !ok {
			return nil, nil
		}
		cur = next
	}
	envTable, ok := cur["env"].(map[string]any)
	if !ok {
		return nil, nil
	}
	out := map[string]string{}
	for k, v := range envTable {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out, nil
}

func (p tomlPatcher) unpatch() (bool, error) {
	original, err := os.ReadFile(p.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	root := map[string]any{}
	if len(bytes.TrimSpace(original)) > 0 {
		if err := toml.Unmarshal(original, &root); err != nil {
			return false, fmt.Errorf("%w: %s: %v", ErrMalformedTOML, p.configPath, err)
		}
	}
	if !deleteNested(root, p.tablePath) {
		return false, nil
	}
	updated, err := toml.Marshal(root)
	if err != nil {
		return false, err
	}
	return true, atomicWrite(p.configPath, updated, 0o600)
}

// entries enumerates all "serverpilot"-style entries under the parent of
// tablePath (e.g. "mcp_servers"). Returns the account suffixes
// (LegacyAccount "" for the bare "serverpilot" entry).
func (p tomlPatcher) entries() ([]string, error) {
	if len(p.tablePath) == 0 {
		return nil, nil
	}
	parent := p.tablePath[:len(p.tablePath)-1]
	b, err := os.ReadFile(p.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	root := map[string]any{}
	if err := toml.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrMalformedTOML, p.configPath, err)
	}
	cur := root
	for _, key := range parent {
		next, ok := cur[key].(map[string]any)
		if !ok {
			return nil, nil
		}
		cur = next
	}
	out := []string{}
	for k := range cur {
		if acct, ok := parseEntryName(k); ok {
			out = append(out, acct)
		}
	}
	sortAccounts(out)
	return out, nil
}

func setNested(root map[string]any, path []string, value any) {
	if len(path) == 0 {
		return
	}
	cur := root
	for _, key := range path[:len(path)-1] {
		next, ok := cur[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[key] = next
		}
		cur = next
	}
	cur[path[len(path)-1]] = value
}

func deleteNested(root map[string]any, path []string) bool {
	if len(path) == 0 {
		return false
	}
	cur := root
	for _, key := range path[:len(path)-1] {
		next, ok := cur[key].(map[string]any)
		if !ok {
			return false
		}
		cur = next
	}
	last := path[len(path)-1]
	if _, ok := cur[last]; !ok {
		return false
	}
	delete(cur, last)
	return true
}
