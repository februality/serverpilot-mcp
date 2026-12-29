# ServerPilot MCP

Manage [ServerPilot](https://serverpilot.io)-hosted sites from Claude Code, Claude Desktop, Cursor, Windsurf, VS Code, or Codex CLI through a single static binary. Built on the [ServerPilot API](https://github.com/ServerPilot/API) and SSH. No runtime dependencies; no hand-edited config files.

> This is an independent, community-built project and is not affiliated with, endorsed by, or sponsored by ServerPilot. "ServerPilot" is a trademark of its respective owner; it is used here only to describe the service this tool integrates with.

## Install

**macOS / Linux:**

```bash
curl -fsSL https://raw.githubusercontent.com/februality/serverpilot-mcp/main/install.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/februality/serverpilot-mcp/main/install.ps1 | iex
```

**Before you start:** grab a Client ID and API Key from the [ServerPilot API page](https://manage.serverpilot.io/account/api) — keep that tab open.

After the installer downloads the binary, it launches a setup wizard. Step through it:

1. **Paste your Client ID** when prompted, then **paste your API Key** (input is hidden). The wizard verifies them against the ServerPilot API and prints a server / app count on success. It stores them in your OS keychain (or a `0600` file where there is none, e.g. on headless Linux). If you want to bypass the keychain, hit Ctrl+C and re-run with `SERVERPILOT_CLIENT_ID=... SERVERPILOT_API_KEY=... serverpilot-mcp setup`.
2. **Confirm SSH key assignment** (default: Yes). The wizard generates an Ed25519 key at `~/.ssh/serverpilot-mcp`, registers it with ServerPilot, and assigns it to every sysuser on your account. Re-running the wizard later is safe — already-assigned users are skipped. Coworkers can share one ServerPilot account: each computer registers its own key, named after its user and computer (e.g. `serverpilot-mcp-andrew@studio`), so you can see in ServerPilot whose key is whose.
3. **Pick which AI tools to patch** from the multi-select list. Detected tools are pre-checked; press space to toggle, enter to confirm. Skip anything you don't want touched.
4. **Restart your AI tool** (quit and relaunch Claude Code, Cursor, etc.). The 25 tools listed below are now available.
5. **Verify** with `serverpilot-mcp doctor` — checks credentials, hits the API, tries a real SSH login on up to three servers, and inspects each patched client config.

If anything looks off, `serverpilot-mcp status` shows what's configured and where, and `serverpilot-mcp setup` is always re-runnable.

## Usage examples

Once the wizard is done and your AI tool has been restarted, just talk to it. Below are five example tasks — light to heavy — that normally measure in hours of careful work, delegated in one sentence each. Prompts and agent responses are illustrative; your own runs will use your real sites and data.

### 1. Get the full picture of a site

> **You:** Tell me everything you can about example.com.
>
> **Agent:**
>
> **example.com** on **web2** (`5.6.7.8`, 2 GB plan)
> - Sysuser: `exampleuser`, path `/srv/users/exampleuser/apps/example/`
> - Runtime: PHP 8.3.12 (server also offers 8.1 and 8.4)
> - SSL: AutoSSL, valid until 2026-08-04
> - Domains: `example.com`, `www.example.com`
>
> **WordPress 6.5.2** (latest)
> - 11 plugins active; 3 have updates available (Elementor, WP Rocket, Yoast SEO)
> - Active theme: `twentytwentyfour` 1.4
> - 47 pages, 312 posts; last published 2026-05-04
> - DB size: 84 MB · autoload: 412 KB
>
> **Disk** — 3.2 GB total under `apps/example/`:
> ```
> 1.8G  wp-content/uploads
> 612M  wp-content/cache
> 388M  wp-content/plugins
>  92M  wp-content/themes
> ```
>
> **Health**
> - PHP error log clean for the past 7 days
> - WP cron healthy (14 events in next 24h)
> - Last `git pull` on `main`: 2026-04-29
> - `HEAD https://example.com/` → `200 OK`, 380 ms
>
> Anything you want to dig into?

### 2. Reclaim disk space on a near-full server

> **You:** web1 is at 92% disk. Find what's filling it and tell me what's safe to delete.
>
> **Agent:** Audited web1 (24 GB / 26 GB used). The big buckets:
>
> ```
> 14.2 GB  apps/example/wp-content/uploads          (live customer media)
>  4.8 GB  apps/oldproject/wp-content/cache         (last write 2025-11)
>  2.1 GB  apps/example/wp-content/backups          (14 plugin-generated copies)
>  1.1 GB  apps/staging/wp-content/debug.log        (WP_DEBUG_LOG left on since Feb)
>  870 MB  /tmp on web1                             (orphaned PHP session files, oldest 2025-08)
> ```
>
> **Safe to reclaim (~7.6 GB):**
> - `oldproject` cache — site last received traffic in November; regenerates on demand.
> - 11 of 14 `example` backup-plugin copies (keep the 3 most recent).
> - `staging/debug.log` — and toggle `WP_DEBUG_LOG` off so it doesn't refill.
> - `/tmp` session files older than 7 days.
>
> **Leaving alone:**
> - `example/wp-content/uploads` (14 GB) — real customer media; needs your call before pruning.
>
> Want me to run the cleanup? Each step is a single `site_exec` you can approve or skip.

### 3. Plan a PHP sunset across the fleet

> **You:** ServerPilot is dropping PHP 8.0 next quarter. Across all my apps, tell me which can move to 8.3 today and which need work first.
>
> **Agent:** 17 apps total: 11 already on 8.1+, 6 on 8.0. Analysis of the 6:
>
> | App | Server | Blockers | Verdict |
> |---|---|---|---|
> | client-1.example.com | web1 | none — WP 6.5.2, all plugins compat | ✅ safe now |
> | client-2.example.com | web1 | `acf-pro 5.12` (8.2 max), `wp-rocket 3.10` (8.2 max) | ⚠️ update plugins first |
> | client-3.example.com | web1 | `revslider 6.5.x` — vendor abandoned, no 8.3 build | 🚫 needs replacement |
> | client-4.example.com | web2 | none | ✅ safe now |
> | legacy.example.com | web2 | custom theme `vintage-2018` uses deprecated `mysql_*` API | 🚫 theme rewrite required |
> | internal.example.com | api1 | none — WP 6.5.2, only 3 plugins | ✅ safe now |
>
> **Suggested sequence:**
> 1. **Upgrade now** (3 apps): `client-1`, `client-4`, `internal`. I can do all three in one pass.
> 2. **Plugin updates first** (1 app): `client-2`. ACF Pro 6.x and WP Rocket 3.16+ are 8.3-compatible.
> 3. **Replace plugin** (1 app): `client-3`. Either license Slider Revolution 6.7+ or migrate sliders to Elementor.
> 4. **Theme rewrite** (1 app): `legacy.example.com`. The `mysql_*` calls will fatal under 8.3 — roughly 8–12 h of work.
>
> Want me to start with step 1?

### 4. Sweep the fleet for WordPress malware

> **You:** Scan every WordPress app on my account for malware indicators — modified core files, suspicious uploads, unfamiliar admin users.
>
> **Agent:** Scanned 17 apps across web1, web2, api1. 14 are clean. Three need attention:
>
> **🚩 oldsite.example.com (web1)** — likely fully compromised
> - `wp-content/uploads/2024/cache.php` (4.1 KB, created 2026-04-22 03:14) contains `eval(base64_decode(...))`. Uploads should never contain executable PHP.
> - Admin user `wp_admin_ZZH` created 2026-04-22 03:11 — same window, email `attacker@protonmail[.]com`.
> - `wp-includes/class-wp-hook.php` SHA-256 differs from upstream WP 6.4.3. Modified 2026-04-22.
>
> **🚩 staging.example.com (web1)**
> - `.htaccess` has a `RewriteRule` redirecting all 404s to `https://farma-spam[.]ru/...`. Added 2026-04-29.
>
> **🚩 client-portal.example.com (web2)**
> - `wp-content/mu-plugins/0-cache.php` looks like a normal mu-plugin but `file_get_contents()`s a remote payload at boot. Uploaded 2026-03-15.
>
> **In priority order:**
> 1. **oldsite.example.com is fully compromised.** Rotate the DB password, delete `wp_admin_ZZH`, restore `class-wp-hook.php` from a clean WP 6.4.3 download, remove `cache.php`, then re-scan.
> 2. **staging.example.com** — strip the `.htaccess` injection.
> 3. **client-portal.example.com** — quarantine `0-cache.php` and audit which IPs hit the site since March 15.
>
> Want me to start with oldsite cleanup?

### 5. Migrate a site between ServerPilot servers

> **You:** Migrate example.com from web1 to web2. Rewrite anything that references the old path, smoke-test the new server, and tell me when it's ready for DNS cutover.
>
> **Agent:** Walking through it.
>
> **Provision (ServerPilot API)**
> - Created app `example` on web2, sysuser `exampleuser2` (action `act_5021`).
> - Created database `example_wp` (action `act_5022`).
> - Set runtime to `php8.3` to match the source.
>
> **Migrate**
> ```
> [web1] mysqldump example_wp | gzip > /tmp/db.sql.gz       (87 MB)
> [web1] tar -czf /tmp/files.tar.gz apps/example/            (428 MB, 9,108 files)
> [transfer] web1 -> local -> web2 via SFTP                  (515 MB in 73s)
> [web2] tar -xzf files.tar.gz                               (extracted)
> [web2] gunzip -c db.sql.gz | mysql example_wp              (47 tables imported)
> ```
>
> **Rewrite**
> - Updated `wp-config.php` to point at the new database; table prefix kept identical.
> - `wp search-replace '/srv/users/exampleuser/apps/example' '/srv/users/exampleuser2/apps/example' --all-tables --skip-columns=guid` → 18 replacements across 4 tables.
>
> **Smoke test**
> - `curl -sI -H 'Host: example.com' http://5.6.7.8/` → `HTTP/1.1 200`, `X-Powered-By: PHP/8.3.12` ✓
> - `wp option get blogname` → `example.com` ✓
> - `wp post list --post_type=page --posts_per_page=1` → returned 1 page ✓
>
> Ready for DNS cutover — point the `example.com` A record at `5.6.7.8`. Want me to tear down the old app on web1 once you confirm DNS has propagated?

## Tools

| Tool | Purpose |
|---|---|
| `sp_list_servers` | List servers with IPs, plans, available runtimes |
| `sp_get_server` | Server details by ID, name, or IP |
| `sp_list_apps` | List apps with server name and sysuser; filter by `server` or `query` (name/domain) |
| `sp_get_app` | App details by ID, name, or domain, including its web-root and log paths (secrets redacted) |
| `sp_create_app` | Create a new app on a server/sysuser; optionally installs WordPress |
| `sp_update_app_runtime` | Change an app's PHP runtime version (validated against the server's available runtimes) |
| `sp_update_app_domains` | Replace the full list of domains an app serves |
| `sp_set_app_ssl` | Configure SSL: enable AutoSSL, toggle ForceSSL, or install a custom certificate (disable SSL with `sp_remove_app_ssl`) |
| `sp_remove_app_ssl` | Remove SSL configuration from an app |
| `sp_list_databases` | List databases; filter by `app`, `server`, or `query` |
| `sp_create_database` | Create a MySQL database (with user) for an app |
| `sp_delete_database` | Delete a database and its user (by ID or name) |
| `sp_update_db_password` | Change a database user's MySQL password (by ID or name) |
| `sp_list_sysusers` | List system users; filter by `server` or `query` |
| `sp_get_action` | Status of an action returned by a write tool; `wait_seconds` (up to 50) waits server-side until it finishes |
| `sp_ssh_setup` | Generate the SSH key, register with ServerPilot, assign to sysusers (all, or scoped by `site` / `users`) |
| `sp_ssh_status` | Show SSH key status (local + remote + per-sysuser); scope with `site` or `server` |
| `sp_ssh_remove` | Unassign this machine's SSH key from sysusers; optionally delete it from ServerPilot. Never touches other keys |
| `site_exec` | Run a shell command on a site's server as the site's sysuser |
| `site_read_file` | Read a text file via SFTP; capped at 2000 lines / 40 KB per call, with `offset` paging and `tail` |
| `site_write_file` | Create or fully replace a file via SFTP (atomic; keeps permissions) |
| `site_edit_file` | Exact-string replacement in a file (atomic) — use instead of rewriting whole files |
| `site_list_files` | List directory contents via SFTP (300 entries per page) |
| `site_download_file` | Copy a server file to this machine (binaries, backups, big logs) |
| `site_upload_file` | Copy a local file to the server |

`site_*` tools accept the app's name or domain (full URLs are fine). All remote file paths are sandboxed to `/srv/users/USERNAME/`; local paths for `site_download_file` / `site_upload_file` are confined to the transfer directory (`~/Downloads/serverpilot-mcp` by default).

List tools (`sp_list_*`, `sp_ssh_status`, `site_list_files`) are paged with `limit` / `offset` so a large account never produces a result too big for the model's context: a page ends at the item limit (100 by default; 300 for `site_list_files`) or about 40 KB, whichever comes first. The first content block is the same JSON value as before (compact-encoded); when there is more, a second block says which `offset` to use next. Lists that fit in one page decode to exactly what they did before.

Every tool carries MCP annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) so clients can auto-approve reads and flag destructive calls, and the server sends workflow instructions (async actions, SSH prerequisite, ServerPilot directory layout) in its `initialize` response.

## CLI

```
serverpilot-mcp setup                       # Interactive wizard (re-runs are safe)
serverpilot-mcp status [--json]             # What's configured and where
serverpilot-mcp doctor                      # Verify creds, API, SSH login, per-client config
serverpilot-mcp install --all               # Patch every detected AI tool
serverpilot-mcp install --client cursor     # Just one
serverpilot-mcp install --all --dry-run     # Preview diffs without writing
serverpilot-mcp install --all --read-only   # Hide every write tool (see Security notes)
serverpilot-mcp uninstall --all             # Reverse the install
serverpilot-mcp uninstall --remove-creds    # Also wipe stored credentials
serverpilot-mcp uninstall --remove-key      # Also delete the local SSH key
serverpilot-mcp serve                       # Run the MCP stdio server (what clients invoke)
serverpilot-mcp update                      # Update to the latest release (--check to only look)
serverpilot-mcp version
```

### Updating

Run `serverpilot-mcp update`, then restart your AI tools. It downloads the latest release from GitHub, verifies its checksum, and replaces the binary; credentials, SSH keys and client configs stay as they are. (Versions before 2.4.0 don't have this command: re-run the installer once with `curl -fsSL https://raw.githubusercontent.com/februality/serverpilot-mcp/main/install.sh | sh -s -- --unattended`.)

Updates are never installed on their own. The MCP server asks GitHub for the latest version at most once a day, and if there is a newer one, your AI tool mentions it. `status` and `doctor` show it too. Set `SP_NO_UPDATE_CHECK=1` to turn the check off.

## Manual configuration

If you'd rather not run the installer, download the binary from [Releases](https://github.com/februality/serverpilot-mcp/releases), put it on your `PATH`, and add this entry to your MCP client config:

**Claude Code (`~/.claude.json`), Claude Desktop, Cursor (`~/.cursor/mcp.json`), Windsurf (`~/.codeium/windsurf/mcp_config.json`):**

```json
{
  "mcpServers": {
    "serverpilot": {
      "command": "/usr/local/bin/serverpilot-mcp",
      "args": ["serve"]
    }
  }
}
```

**VS Code (`~/.vscode/mcp.json`)** uses `servers` (not `mcpServers`) and requires `type`:

```json
{
  "servers": {
    "serverpilot": {
      "type": "stdio",
      "command": "/usr/local/bin/serverpilot-mcp",
      "args": ["serve"]
    }
  }
}
```

**Codex CLI (`~/.codex/config.toml`):**

```toml
[mcp_servers.serverpilot]
command = "/usr/local/bin/serverpilot-mcp"
args = ["serve"]
```

Then either run `serverpilot-mcp setup --skip-clients` to handle credentials and SSH key, or set these env vars in your shell:

```bash
export SERVERPILOT_CLIENT_ID=cid_xxxxxxxxxxxx
export SERVERPILOT_API_KEY=sk_xxxxxxxxxxxxxxxxxxxxxxxx
```

## Multiple ServerPilot accounts

Run setup once per account, naming each one:

```sh
serverpilot-mcp setup --account acme
serverpilot-mcp setup --account globex
```

Each account gets its own MCP-client entry (`serverpilot-acme`, `serverpilot-globex`), keychain-stored credentials, and SSH key pair (`~/.ssh/serverpilot-mcp-acme`). An existing single-account install — its `serverpilot` entry, keychain credentials, and `~/.ssh/serverpilot-mcp` key — is left untouched.

Inspect or manage configured accounts:

```sh
serverpilot-mcp accounts list
serverpilot-mcp accounts remove --account acme --yes
serverpilot-mcp uninstall --account acme --all
```

Each entry runs an independent `serve` process bound to its own account; tool names are namespaced by your MCP client.

## Configuration

Environment variables (all optional except credentials):

| Variable | Default | Purpose |
|---|---|---|
| `SERVERPILOT_CLIENT_ID` | — | ServerPilot API client ID (overrides keychain) |
| `SERVERPILOT_API_KEY` | — | ServerPilot API key (overrides keychain) |
| `SP_SSH_KEY_PATH` | `~/.ssh/serverpilot-mcp` | SSH private key path |
| `SP_SSH_KEY_NAME` | `serverpilot-mcp-<user>@<computer>` | Name the key is registered under in ServerPilot. If another key already has it, part of the fingerprint is appended. Setup also renames this computer's key if it still has the old default name; a name you chose yourself is kept |
| `SP_KNOWN_HOSTS_PATH` | `~/.ssh/serverpilot-mcp_known_hosts` | TOFU host-key file (separate from your personal `~/.ssh/known_hosts`) |
| `SP_CACHE_TTL_SECONDS` | `300` | API response cache TTL |
| `SP_SSH_TIMEOUT_MS` | `30000` | SSH connection timeout |
| `SP_SITE_EXEC_TIMEOUT_MS` | `120000` | `site_exec` default timeout. Pass `timeout: 0` from the tool call to disable. |
| `SP_TRANSFER_DIR` | `~/Downloads/serverpilot-mcp` | The only local directory `site_download_file` writes into and `site_upload_file` reads from |
| `SP_INSECURE_DISABLE_HOST_KEY_CHECK` | unset | Set to `1` to bypass host-key verification (testing only — logs a warning) |
| `SP_NO_UPDATE_CHECK` | unset | Set to `1` to stop the daily check for a newer release |
| `SP_READ_ONLY` | unset | Set to `1` to hide every write tool (`sp_create_app`, `sp_update_app_runtime`, `sp_update_app_domains`, `sp_set_app_ssl`, `sp_remove_app_ssl`, `sp_create_database`, `sp_delete_database`, `sp_update_db_password`, `sp_ssh_setup`, `sp_ssh_remove`, `site_exec`, `site_write_file`, `site_edit_file`, `site_upload_file`) so the AI tool can read but cannot change anything. `setup` and `install` both accept `--read-only` to bake this into the client config. |
| `SP_ACCOUNT` | unset | Named ServerPilot account this `serve` process is bound to. Set automatically by `setup --account <name>` / `install --account <name>` in the patched client config — don't set manually unless you know what you're doing. |

## Building from source

Requires Go 1.25+.

```bash
git clone https://github.com/februality/serverpilot-mcp
cd serverpilot-mcp
go build -o serverpilot-mcp ./cmd/serverpilot-mcp
go test ./...
```

## Security notes

> ⚠️ **Safety.** We deliberately left out the API tools for deleting sites, servers, and sysusers, so your model can't tear those down through ServerPilot itself. It *can* delete databases (`sp_delete_database`) and SSL config (`sp_remove_app_ssl`), and create apps and databases. It also has shell access as your sysuser, so it can `rm -rf` your site files, drop database tables, overwrite files with no backup, change PHP runtimes, and reset database passwords. Read what it's about to do before you approve it, and keep your own backups. If you'd rather not give it any write capability, see read-only mode below.
>
> **Read-only mode.** If you'd rather not give the AI tool any way to change things, run `serverpilot-mcp setup --read-only` (or pass `--read-only` to `install`). The MCP server will start up with every write tool hidden — the fourteen writes (`sp_create_app`, `sp_update_app_runtime`, `sp_update_app_domains`, `sp_set_app_ssl`, `sp_remove_app_ssl`, `sp_create_database`, `sp_delete_database`, `sp_update_db_password`, `sp_ssh_setup`, `sp_ssh_remove`, `site_exec`, `site_write_file`, `site_edit_file`, `site_upload_file`) never appear in `tools/list`, so the model is technically unable to call them. `site_download_file` stays available without its `overwrite` option (it reads from the server and only creates new files inside the local transfer directory), and symlinks that resolve outside the sysuser's home are refused. `serverpilot-mcp status` shows which clients are configured this way.

- **Credentials** are stored in the OS keychain (macOS Keychain / Windows Credential Manager / Linux Secret Service) or a `0600` file in your config directory if no keychain is available. Env vars override both.
  - **macOS:** releases before 2.4.2 kept the credentials in that file (`~/Library/Application Support/serverpilot-mcp/credentials.json`) instead of the Keychain. Newer versions move them to the Keychain the first time they run and delete the file.
  - The Keychain only lets the program that saved the credentials read them. `serverpilot-mcp update` hands them over to the new version; if you replace the binary another way, macOS asks for permission once: choose **Always Allow**.
- **SSH host keys** are pinned on first contact (TOFU) into `~/.ssh/serverpilot-mcp_known_hosts`, separate from your personal `known_hosts`. A subsequent mismatch fails loud and refuses to connect; remove the offending line manually if you genuinely re-imaged the server.
- **File operations** are sandboxed to `/srv/users/USERNAME/`. Path traversal attempts are rejected before reaching SFTP, with a fuzz test guarding the boundary.
- **`sp_get_app`** does not expose the WordPress admin password or SSL key/cert material. Read those from the server itself (`wp-config.php`, `/etc/letsencrypt/...`) via `site_read_file` if needed.
- **`site_exec`** has a 2-minute default timeout (in milliseconds; values under 1000 are rejected as a likely seconds mix-up). Pass `timeout: 0` from the tool call to disable for long-running tasks. On timeout or client cancellation a kill signal is sent and the output so far is returned; some SSH servers ignore the signal, so the result says the process may still be running. Output beyond ~44 KB keeps the start and end (results stay under the 50,000-character size at which Claude Code moves a tool result out of the conversation into a file). Note that some MCP clients time out tool calls after 60 seconds by default (Codex CLI `tool_timeout_sec`); raise that for long commands.
- **`site_read_file`** returns the file text in the first content block exactly as stored; when the read is partial (over 2000 lines / 40 KB, or `offset`/`tail`), a separate block says how to continue, so truncation markers never end up in the content.
- **Writes** (`site_write_file`, `site_edit_file`, `site_upload_file`) go through a private (0600) temp file and an atomic rename, keep the original permissions (including setgid) and owner/group, and refuse files without write permission (e.g. a `wp-config.php` locked to `0400`) instead of silently replacing them.
- **File transfer** never touches your local filesystem outside `SP_TRANSFER_DIR`, so a prompt-injected model can't overwrite your dotfiles or upload your SSH keys.

## License

MIT
