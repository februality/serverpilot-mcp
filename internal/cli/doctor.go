package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/februality/serverpilot-mcp/internal/clients"
	"github.com/februality/serverpilot-mcp/internal/config"
	"github.com/februality/serverpilot-mcp/internal/creds"
	"github.com/februality/serverpilot-mcp/internal/spapi"
	mcsh "github.com/februality/serverpilot-mcp/internal/ssh"
)

func NewDoctor() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose installation, credentials, and per-client configs",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runDoctor()
		},
	}
}

func runDoctor() error {
	fmt.Println("Running diagnostics…")
	fmt.Println()
	printUpdateLine(0)

	accts := discoveredAccounts()
	if len(accts) == 0 {
		fmt.Println("  ✗ No accounts configured. Run: serverpilot-mcp setup")
		return errors.New("missing credentials")
	}

	var firstErr error
	for _, account := range accts {
		fmt.Printf("Account: %s\n", accountLabel(account))
		if err := doctorAccount(account); err != nil && firstErr == nil {
			firstErr = err
		}
		fmt.Println()
	}
	if firstErr == nil {
		fmt.Println("All checks complete.")
	}
	return firstErr
}

func doctorAccount(account string) error {
	r, err := creds.ResolveAPICredentialsFor(account)
	switch {
	case err != nil:
		fmt.Printf("  ✗ Credentials store error: %s\n", err)
		return err
	case r.Source == creds.SourceNotFound:
		cmd := "serverpilot-mcp setup"
		if account != "" {
			cmd = fmt.Sprintf("serverpilot-mcp setup --account %s", account)
		}
		fmt.Printf("  ✗ No credentials configured. Run: %s\n", cmd)
		return fmt.Errorf("missing credentials for %s", accountLabel(account))
	default:
		fmt.Printf("  ✓ Credentials available (source: %s)\n", r.Source)
	}

	cache := spapi.NewTTLCache(60)
	apiClient := spapi.NewClient(r.ClientID, r.APIKey)
	servers := spapi.NewServersAPI(apiClient, cache)
	srvList, err := servers.List()
	if err != nil {
		fmt.Printf("  ✗ ServerPilot API: %s\n", err)
		return err
	}
	fmt.Printf("  ✓ ServerPilot API reachable (%d servers)\n", len(srvList))

	setupCmd := "serverpilot-mcp setup"
	if account != "" {
		setupCmd += " --account " + account
	}
	keyPath, _, knownHosts := config.AccountDefaults(account)
	expanded, _ := config.ExpandHome(keyPath)
	knownHosts, _ = config.ExpandHome(knownHosts)
	var sshErr error
	fingerprint, err := mcsh.LocalFingerprint(expanded)
	switch {
	case err != nil:
		sshErr = err
		fmt.Printf("  ✗ SSH key: %s\n", err)
	case fingerprint == "":
		fmt.Printf("  ✗ SSH key missing at %s — run setup\n", expanded)
	default:
		fmt.Printf("  ✓ SSH key at %s (%s)\n", expanded, fingerprint)
		pool := mcsh.NewPool(expanded, sshCheckTimeoutMs, mcsh.NewHostKeyVerifier(knownHosts, false))
		defer pool.Close()
		sshErr = checkSSH(os.Stdout, spapi.NewSSHKeysAPI(apiClient), srvList, fingerprint, setupCmd, func(host, user string) error {
			_, release, err := pool.Get(host, user)
			if err == nil {
				release()
			}
			return err
		})
	}

	fmt.Println("  MCP-client configs:")
	for _, p := range clients.All(account) {
		_, path, _ := p.Detect()
		entries, err := p.Entries()
		if err != nil {
			fmt.Printf("    ✗ %-16s %s\n", p.DisplayName(), err)
			continue
		}
		hasEntry := false
		for _, e := range entries {
			if e == account {
				hasEntry = true
				break
			}
		}
		if !hasEntry {
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
				fmt.Printf("    · %-16s no config file at %s\n", p.DisplayName(), path)
			} else {
				fmt.Printf("    · %-16s no entry for this account\n", p.DisplayName())
			}
			continue
		}
		roSuffix := ""
		if env, envErr := p.CurrentEnv(); envErr == nil && config.IsTrueEnv(env[readOnlyEnvVar]) {
			roSuffix = "  [read-only]"
		}
		fmt.Printf("    ✓ %-16s configured at %s%s\n", p.DisplayName(), path, roSuffix)
	}
	return sshErr
}

const (
	sshCheckTimeoutMs  = 10000
	sshCheckMaxServers = 3
)

// checkSSH verifies that this machine's key is the one registered with
// ServerPilot and that it can log in, trying one system user on each of up to
// sshCheckMaxServers servers.
func checkSSH(w io.Writer, sshkeys *spapi.SSHKeysAPI, servers []spapi.SPServer, fingerprint, setupCmd string, login func(host, user string) error) error {
	key, err := sshkeys.FindByFingerprint(fingerprint)
	if err != nil {
		fmt.Fprintf(w, "  ✗ SSH key lookup: %s\n", err)
		return err
	}
	if key == nil {
		fmt.Fprintf(w, "  ✗ This computer's SSH key is not registered with ServerPilot. Run: %s\n", setupCmd)
		return errors.New("SSH key not registered with ServerPilot")
	}
	detail, err := sshkeys.Get(key.ID)
	if err != nil {
		fmt.Fprintf(w, "  ✗ SSH key lookup: %s\n", err)
		return err
	}
	fmt.Fprintf(w, "  ✓ SSH key registered with ServerPilot as %q (%d system users)\n", key.Name, len(detail.SysUsers))
	if len(detail.SysUsers) == 0 {
		fmt.Fprintf(w, "  · SSH key is not assigned to any system user, so site tools can't connect. Run: %s\n", setupCmd)
		return nil
	}

	pending := map[string]spapi.SPServer{}
	for _, s := range servers {
		if s.LastAddress != "" {
			pending[s.ID] = s
		}
	}
	type target struct {
		srv  spapi.SPServer
		user string
	}
	var targets []target
	for _, u := range detail.SysUsers {
		if srv, ok := pending[u.ServerID]; ok && len(targets) < sshCheckMaxServers {
			targets = append(targets, target{srv, u.Name})
			delete(pending, u.ServerID)
		}
	}
	// Without this, listing a few servers reads as "only these work".
	if len(targets) < len(servers) {
		fmt.Fprintf(w, "  · Testing SSH login on a sample of %d of your %d servers; the others are not checked:\n", len(targets), len(servers))
	}
	var firstErr error
	for _, t := range targets {
		if err := login(t.srv.LastAddress, t.user); err != nil {
			fmt.Fprintf(w, "  ✗ SSH login to %s: %s\n", t.srv.Name, err)
			if firstErr == nil {
				firstErr = fmt.Errorf("SSH login to %s failed", t.srv.Name)
			}
			continue
		}
		fmt.Fprintf(w, "  ✓ SSH login works on %s (as %s)\n", t.srv.Name, t.user)
	}
	return firstErr
}
