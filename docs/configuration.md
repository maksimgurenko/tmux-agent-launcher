# Configuration

The default file is `$XDG_CONFIG_HOME/tmux-agent-launcher/config.toml`, falling back to `~/.config/tmux-agent-launcher/config.toml` when XDG configuration home is unset, empty or relative. Defaults work without a file. Create the complete example with:

```sh
tmux-agent-launcher config init
```

Existing files are preserved. `--config FILE` selects another file and fails if that file is missing. Precedence is built-in defaults, TOML, then explicit CLI options. Configuration is read on each launch. Profile command changes affect newly created sessions; live sessions retain their running agent.

## Terminal and menu

To theme the Rofi session, project, and path pickers, place a Rasi theme at `$XDG_CONFIG_HOME/tmux-agent-launcher/rofi.rasi` (normally `~/.config/tmux-agent-launcher/rofi.rasi`). If the file is absent, Rofi uses its usual theme.

Place top-level keys before any TOML table:

```toml
picker = "rofi"
terminal = "kitty"
presentation = "float"
```

| Setting | Values |
|---|---|
| `picker` | `rofi`, `fuzzel`, `wofi`, `fzf` |
| `terminal` | `kitty`, `foot`, `alacritty`, `wezterm`, `custom` |
| `presentation` | `float`, `tile` |

Install the selected programs independently. Menu styling uses the provider's own configuration. Additional menu providers require an adapter; arbitrary menu command templates are not supported. fzf needs a TTY; a desktop launch opens one terminal for selection and attachment.

Session and project searches are case insensitive, including queries containing uppercase letters: `new`, `New` and `NEW` all match `New`. Result ordering uses the provider's existing settings and scoring; matching capitalization does not receive a separate ranking bonus.

## Agent profiles

The presets are Codex (`codex --yolo`), Claude (`claude --dangerously-skip-permissions`), Pi (`pi --approve`) and OpenCode (`opencode --auto`). These select each CLI's supported unattended policy; their semantics differ. [Upstream references](upstream.md).

Override a preset or add another named profile:

```toml
[profiles.codex]
command = ["codex", "--yolo"]
shell = "zsh" # Optional; omit for direct execution.

[profiles.codex-work]
label = "Codex (work)"
command = ["codex", "--yolo"]
env = { EDITOR = "nvim" }

[profiles.pi]
enabled = false
```

IDs allow letters, digits, underscores and hyphens. An added profile requires a nonempty command array; its label defaults to its ID, and `enabled` defaults to true. Omitted preset fields remain intact. Command arrays replace the whole command, with each argument represented separately. Environment maps replace that profile's configured map and override inherited values for the agent process. Credentials and native agent settings stay with the agent CLI or inherited environment.

Each new agent receives the launcher's current environment snapshot plus its profile overrides and tmux connection variables. If the snapshot omits TERM, the agent receives tmux's terminal type. Unrelated variables removed from the launcher environment are not restored from an older tmux server. Relative commands and relative or empty PATH entries resolve against the selected project directory. The menu and `doctor` defer these executable checks until a project is selected.

### Interactive shell profiles

Set `shell = "zsh"` (or a path to an executable named `zsh`) to start a login/interactive shell in the selected project instead of executing the command directly. The default, an omitted or empty `shell`, preserves direct execution and its existing lifecycle. Shell arguments such as `"zsh -il"` are not accepted in this field. Automatic shell startup currently supports Zsh only; Bash and Fish are not adapters for this mode.

The normal `.zshenv`, `.zprofile`, `.zshrc` and `.zlogin` startup chain runs before the command. Existing `ZDOTDIR`, including changes made by `.zshenv`, is respected. Once startup and the first prompt hooks finish, a one-time line-editor hook enters the configured command. It resolves shell functions and aliases and uses the initialized PATH and environment, including editor settings. Each argument remains a quoted literal, including empty strings and shell metacharacters. Profile environment overrides initialize the shell; user startup files can subsequently change those values.

The menu checks the selected shell rather than requiring the agent executable to exist before startup. This permits commands provided by shell functions, aliases or startup PATH changes. `doctor` reports that the agent will be resolved after shell startup. A missing agent command is reported by the interactive shell, which remains open so the user can correct it.

After the agent exits, its shell remains usable and the managed session remains attachable. A new attachment or nested shell does not automatically start the agent again. Profile changes apply to new sessions; existing sessions retain their current process. Close the shell to end a shell profile's session.

The launcher does not edit startup files. A private, one-use `.zshenv` shim restores the original `ZDOTDIR`, removes itself, loads the user's `.zshenv`, and registers an editor callback that waits for the main prompt and user line initialization. Normal assignments to prompt-hook arrays or line-init widgets do not remove this callback. The temporary directory is mode 0700 and its file is mode 0600. It uses the invoking environment's `TMPDIR`, defaulting to `/tmp`. An interruption before shell startup can leave that directory, as with a launch snapshot. This mode requires normal Zsh startup and enabled ZLE; startup files that deliberately exit or disable those facilities cannot provide automatic prompt entry.

`codex-work` gets distinct sessions from `codex`, even when both launch the same CLI. Disabling/removing a profile or uninstalling its executable does not hide its live sessions.

## Search roots

```toml
[search]
roots = ["~/projects", "~/src"]
mode = "git"
max_depth = 7
cache = true
exclude_hidden = false
exclude = [".git", ".cache", "node_modules", ".venv", "target"]
```

`mode = "git"` discovers only Git working trees. `mode = "all"` makes every ordinary directory eligible. Roots default to `["~"]`. `~` and `~/...` expand; other relative paths use the invocation's working directory. Arrays replace their defaults rather than concatenate.

In Rofi, **Enter path…** shows directory suggestions as you type. Start with `~/`, an absolute path, or a name relative to your home directory. Use the arrow keys to highlight a folder. Tab fills its name, typing `/` lists its children, and Enter opens the highlighted directory. Escape cancels. Type a leading dot to include hidden folders. Manual selection works outside the search roots.

`max_depth` limits traversal below each search root. The root is depth 0; `max_depth = 7` includes eligible directories at depth 7 and does not traverse their children. The default, `0`, preserves unlimited depth. Add a deeper collection as another search root to search it independently. `--max-depth N` overrides the configured value; negative values are rejected.

Set `exclude_hidden = true` to skip directories whose names start with `.` and everything beneath them in both discovery modes. It defaults to `false`; the configured `exclude` patterns still apply. Explicit search roots are honored even when dot-prefixed or inside a hidden directory; hidden descendants of those roots are still skipped. This setting only affects discovery: explicit `--directory` launches and existing live sessions remain available.

Exclusions are globs matched against directory basenames, or paths relative to a root when the pattern contains `/`. Discovery recognizes nested repositories, submodules and worktrees. It ignores `.gitignore`, excludes bare repository storage in Git mode and never traverses `.git` metadata. Linked worktrees outside the roots are not added automatically. Canonical directories are deduplicated; directory symlinks are not recursively followed. Missing roots are diagnosed while other roots continue. Paths containing control characters are unsupported.

Project caching is enabled by default. The first search scans and saves its results. Later searches open the picker from that saved list without walking the roots. When the list is at least five minutes old, using it starts a detached refresh; the current picker keeps its original list and the next invocation sees the refreshed results. There is no persistent daemon or timer. Set `cache = false` to scan on every search.

To make a newly created project visible immediately, or prepare the cache before opening a picker, run:

```sh
tmux-agent-launcher refresh
tmux-agent-launcher refresh --max-depth 7
```

Refresh uses the same configuration and search overrides as a normal launch, without requiring tmux, a picker or a terminal. Changing roots, discovery mode, exclusions (including `exclude_hidden`) or depth selects a separate cache; relative roots are resolved using the invocation's directory. Use identical overrides for refresh and launch. A missing or corrupt cache is rebuilt; unavailable cache storage falls back to an uncached scan. The first scan after a settings change can still take time.

Cached paths are rechecked after selection. Deleted paths and paths redirected to another canonical directory are rejected with a refresh hint. In Git mode, a selected directory must still be a Git working tree. Existing live-session selection continues to skip discovery. Cancellation starts no agent; an already started background refresh can finish independently.

Private JSON lists and refresh locks live under `$XDG_CACHE_HOME/tmux-agent-launcher/projects` (default `~/.cache/tmux-agent-launcher/projects`). Refreshes serialize per search configuration and replace lists atomically, so readers can use the previous complete list during a refresh. These regenerable files can be removed when the launcher is not in use.

## Custom terminals and Ghostty

A custom terminal must accept a child executable and its arguments. Exactly one standalone `{command}` expands to that argument list; `{app_id}` expands to `tmux-floating` or `tmux-tiling`. Other placeholders are rejected. No shell evaluation is added by the launcher.

For Ghostty on Linux, this template matches its documented `-e` and class options:

```toml
terminal = "custom"

[terminals.custom]
command = ["ghostty", "--class=org.tmuxagentlauncher.{app_id}", "-e", "{command}"]
```

Set the top-level `terminal` field in its existing location, before tables. Ghostty requires a valid GTK application ID, hence the dotted prefix. Its `-e` mode passes arguments without shell expansion and starts a separate instance. See [Ghostty's class option](https://ghostty.org/docs/config/reference#class), [initial command](https://ghostty.org/docs/config/reference#initial-command) and [GTK ID rules](https://docs.gtk.org/gio/type_func.Application.id_is_valid.html).

Compositor rules must match `org.tmuxagentlauncher.tmux-floating` / `org.tmuxagentlauncher.tmux-tiling` for this template. The supplied Hyprland example uses the built-in adapters' unprefixed identities; adapt its class expressions and reload the compositor. The Ghostty template is documentation-based and has not had a real graphical workflow check. Kitty's real workflow is tested; the remaining built-in adapters have contract tests, as described in [README.md](../README.md#requirements).

## Overrides and checks

```sh
tmux-agent-launcher doctor
tmux-agent-launcher doctor --terminal foot --picker fuzzel
tmux-agent-launcher --terminal foot --picker fuzzel
tmux-agent-launcher --profile codex-work
tmux-agent-launcher --profile codex --directory ~/projects/example
tmux-agent-launcher --root ~/projects --root ~/src --discovery all
tmux-agent-launcher --max-depth 7
tmux-agent-launcher refresh --root ~/projects --max-depth 7
```

`--directory` requires `--profile` and bypasses discovery. Repeated `--root` flags replace configured roots. `--tmux-socket FILE` selects another server and preserves it across terminal attachment. `--help` lists all options. Unknown TOML keys, unsupported choices and invalid commands are errors. `doctor` checks configuration and dependencies without starting agents; optional missing agent executables are informational.

## Remote Codex

On the initiating machine, add a peer and supply both named variables in the environment that launches the picker.

```toml
[[peers]]
name = "Build machine"
host = "build.example"
search_port = 9330
search_token_env = "BUILD_FOLDER_TOKEN"
codex_endpoint = "wss://build.example:9443"
codex_token_env = "BUILD_CODEX_TOKEN"
profile = "codex"
```

`host` accepts a hostname or IP address. `transport` defaults to `codex`; see [SSH peers](#remote-agents-over-ssh) for other agents. `profile` defaults to `codex` and can name a custom Codex profile. Set `hide_local_action = true` on a profile dedicated to peer launches to omit its standalone local menu entry. Its command runs locally with its configured arguments and environment. The launcher appends `--remote ENDPOINT --remote-auth-token-env VARIABLE -C REMOTE_DIRECTORY`. Use a Codex CLI with these options. Codex accepts bearer tokens over `wss://` or loopback `ws://`. Include an explicit port for either form.

For a desktop launcher that does not inherit shell variables, set optional `search_token_file` and `codex_token_file` paths in the peer table. Each file supplies that token in place of the environment value. Use an absolute path or `~/` and a private, single-line token file. The TUI receives its token in the named environment variable.

On the destination, use its reachable interface address and the same search port. Supply the matching folder token to the service through its named environment variable.

```toml
[folder_service]
listen = "192.0.2.10"
port = 9330
token_env = "LOCAL_FOLDER_TOKEN"
```

The service authenticates requests to list and resolve any directory accessible to its user, including folders outside the project search roots. Folder requests carry a bearer token over HTTP. Use a protected network such as Tailscale or a loopback tunnel for confidentiality. Keep token values out of TOML and command lines.

To run the listener in the foreground, use `tmux-agent-launcher serve-folders [--config FILE]`. For the default user installation, put `LOCAL_FOLDER_TOKEN=...` in a private, mode-0600 `~/.config/tmux-agent-launcher/folders.env` and install the supplied unit from the checkout or extracted release.

```sh
install -Dm644 examples/tmux-agent-launcher-folders.service \
  ~/.config/systemd/user/tmux-agent-launcher-folders.service
systemctl --user daemon-reload
systemctl --user enable --now tmux-agent-launcher-folders.service
```

Adjust the unit's executable path for a custom installation prefix. Restart it after changing its configuration or token. To start the user manager at boot before the first login, enable lingering for the service account with `loginctl enable-linger USER`.

Configure the Codex app server independently on the destination. For example, run the following behind a TLS WebSocket reverse proxy serving the configured endpoint. The absolute token file holds the value referenced by the initiating machine's `codex_token_env`.

```sh
codex app-server --listen ws://127.0.0.1:9444 \
  --ws-auth capability-token --ws-token-file /absolute/path/to/private-token
```

Select **New Codex [build.example]** in **Agent session**. The path picker requires Rofi locally, including when another picker handles the first menu. Tab completes a suggestion, `/` lists children and Enter validates the path on the destination. If the host fails, Enter retries the search and Escape cancels. **Attach [codex] [build.example]** reopens the local tmux session without contacting the folder service. For two-way launches, configure an inbound service and an outbound peer on each machine.

## Remote agents over SSH

Agents without a remote client, such as Claude Code, run on the peer itself. Set `transport = "ssh"` on the peer and omit the Codex endpoint and token fields. The folder search service is still required.

```toml
[profiles.claude-peer]
label = "Claude"
hide_local_action = true
command = ["claude", "--dangerously-skip-permissions"]

[[peers]]
name = "Build machine"
host = "build.example"
transport = "ssh"
profile = "claude-peer"
search_port = 9330
search_token_env = "BUILD_FOLDER_TOKEN"
```

Selecting the entry opens a terminal running `ssh -t -- HOST` directly; no local tmux session is created. On the peer, `tmux new-session -A` opens or reattaches an ordinary tmux session named `/@ssh/{profile}/absolute/project/path/`, running the profile command in the selected directory. The peer's own status line, windows and prefix work as usual, including windows the agent opens itself. The session survives dropped connections and closed terminals; select the same entry and directory again to reattach. Initiating machines that use the same profile ID and directory share it. The peer session records the profile, project and launcher ownership, so a launcher on the peer lists it under **Attach**. The initiating machine's **Attach** list does not include it. The peer's tmux client always writes UTF-8 (`tmux -u`), because SSH commands often run without a locale.

`host` must work as an SSH destination, either directly or through an alias in `~/.ssh/config`. SSH prompts, such as a password or security-key touch, appear in the session window. The peer needs `tmux` and the agent on the `PATH` of a non-interactive SSH command. The profile's `env` applies to the local `ssh` process, not the remote agent. Use `env NAME=value ...` in `command` to set remote variables. Shell profiles (`shell`) are not supported for SSH peers. The menu entry is **New LABEL [host]**, using the profile's label. Only `ssh` must be installed locally.

Optional `ssh_command` replaces the local `ssh` argv in front of `-t -- HOST REMOTE-COMMAND`. Use it for SSH options, such as `["ssh", "-o", "ServerAliveInterval=30"]`, or for a local wrapper that ends by running `ssh` with its remaining arguments. Its first element must be available locally.
