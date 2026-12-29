package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	"github.com/februality/serverpilot-mcp/internal/creds"
	"github.com/februality/serverpilot-mcp/internal/update"
	"github.com/februality/serverpilot-mcp/internal/wizard"
)

const updateCheckTimeout = 5 * time.Second

func newUpdater() *update.Updater {
	// GoReleaser sets Commit; a plain `go build` leaves it "unknown".
	return update.New(Version, Commit == "unknown")
}

func NewUpdate() *cobra.Command {
	var checkOnly bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update to the latest release",
		Long: "Downloads the latest release from GitHub, verifies its checksum, and\n" +
			"replaces this binary. Credentials, SSH keys and MCP-client configs are\n" +
			"not touched. Restart your AI tools afterwards to load the new version.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runUpdate(cmd.Context(), newUpdater(), checkOnly)
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "only report whether an update is available")
	return cmd
}

func runUpdate(ctx context.Context, u *update.Updater, checkOnly bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	latest, err := u.Latest(ctx)
	if err != nil {
		return err
	}
	if !u.IsNewer(latest) {
		fmt.Printf("serverpilot-mcp %s is up to date (latest release: %s).\n", u.Current, latest)
		fmt.Println("If an AI tool still reports an update, restart it.")
		return nil
	}
	if checkOnly {
		fmt.Printf("serverpilot-mcp %s is available (installed: %s).\n", latest, u.Current)
		return nil
	}
	if u.SourceBuild {
		return errors.New("this binary was built from source; pull the latest code and rebuild it instead")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	fmt.Printf("Updating serverpilot-mcp %s → %s…\n", u.Current, latest)
	takeOver := func(string) {}
	u.BeforeReplace = func() { takeOver = releaseCredentials() }
	err = u.Install(ctx, latest, exe)
	takeOver(exe)
	if err != nil {
		return fmt.Errorf("update failed, %s is still installed: %w", u.Current, err)
	}
	fmt.Printf("✓ Updated %s\n", exe)
	fmt.Println("Restart your AI tools (Claude Code, Codex, Cursor, …) to load the new version.")
	return nil
}

// releaseCredentials lets the new version use the stored logins without macOS
// asking for permission (see creds.ReleaseFromKeychain). takeOver must be
// called once the binary has been replaced, or the update has failed.
func releaseCredentials() (takeOver func(exe string)) {
	released, err := creds.ReleaseFromKeychain()
	return func(exe string) {
		if err != nil {
			fmt.Println("  macOS may now ask whether serverpilot-mcp may use its saved login. Choose Always Allow.")
		}
		if !released {
			return
		}
		// Any command that opens the credentials store takes them over. If
		// this fails, the next start does it.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = exec.CommandContext(ctx, exe, "accounts", "list").Run()
	}
}

// printUpdateLine tells a person at the terminal about a newer release.
func printUpdateLine(maxAge time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	defer cancel()
	if latest := newUpdater().Available(ctx, maxAge); latest != "" {
		fmt.Printf("Update available: %s (installed: %s). Run: %s update\n\n", latest, Version, ownCommand())
	}
}

// ownCommand is what to type to run this binary.
func ownCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return "serverpilot-mcp"
	}
	command, _ := wizard.ShellCommand(exe)
	return command
}

// updateNotice starts a background check (now, then daily) and returns the
// function the MCP server calls to get a notice for the model. It never makes
// a tool call wait for the network.
func updateNotice(u *update.Updater) func() string {
	var latest atomic.Value
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
			latest.Store(u.Available(ctx, update.CheckInterval))
			cancel()
			time.Sleep(update.CheckInterval)
		}
	}()
	return func() string {
		v, _ := latest.Load().(string)
		if v == "" || !u.ClaimNotice() {
			return ""
		}
		return noticeText(v, u.Current)
	}
}

func noticeText(latest, current string) string {
	return fmt.Sprintf("[serverpilot-mcp notice, not part of the result] Version %s of this MCP server is available (installed: %s). "+
		"Finish the task first, then mention this once to the person: they can update by running `%s update` in a terminal and restarting this app. "+
		"Do not run the update yourself unless they ask.", latest, current, ownCommand())
}
