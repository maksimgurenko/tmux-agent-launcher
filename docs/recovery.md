# Restore a local workspace

Enable the user timer once, then choose **Restore previous workspace** in the launcher after a reboot or tmux server restart. Each entry shows the save time, workspace ID, session count and conversation count. This action creates missing sessions and opens one configured terminal per new session. The ordinary Attach actions remain available.

## Enable autosave

Use a launcher built from this revision. Run these commands from the checkout or extracted release after installing it. The example service expects the executable in `~/.local/bin` and uses the default tmux socket and launcher configuration.

```sh
unit_dir="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
mkdir -p "$unit_dir"
cp examples/tmux-agent-launcher-save.service examples/tmux-agent-launcher-save.timer "$unit_dir/"
systemctl --user daemon-reload
systemctl --user enable --now tmux-agent-launcher-save.timer
systemctl --user list-timers tmux-agent-launcher-save.timer
```

The first check runs about a second after activation. The timer then checks every 30 seconds with one-second accuracy while the user manager is running, including when all tmux clients are detached. A workspace that exists for less than one interval can be missed. Run `tmux-agent-launcher save` immediately before a planned restart to close that gap. No tmux plugin or shell startup edit is required.

For a different install location or socket, adjust the service's `ExecStart` before enabling it. Pass the same `--tmux-socket /absolute/path` to the launcher and to recovery commands. The timer clears inherited `TMUX` and `TMUX_PANE`. Custom `CODEX_HOME` and `CLAUDE_CONFIG_DIR` directories must be absolute and match the agents' settings in the service environment.

## Inspect and recover

```sh
tmux-agent-launcher save
tmux-agent-launcher snapshots
tmux-agent-launcher restore
tmux-agent-launcher restore --detached --snapshot 12
tmux-agent-launcher discard --snapshot 12
```

- **save** scans only locally owned sessions. A missing server, no identified conversations or an unchanged workspace creates no new save.
- **snapshots** lists IDs for the selected machine and socket. Use the number without the leading hash. The current workspace and up to nine earlier changes rotate automatically. Each departed server's last workspace stays protected separately, even across multiple reboots.
- **restore** selects the newest protected workspace by default, falling back to the current workspace. Use `--snapshot` to select a particular ID. Use `--detached` to rebuild in the background and attach from the launcher later.
- **discard** removes only the protected save with the exact supplied ID. It leaves live sessions and the agents' own history alone.

A new server can save independently before you restore. Successful recovery releases the selected save from protection. If the server stops again before the first autosave, the recovered workspace can still be recovered from the current save or history. A conflict or partial failure keeps the protected save. Existing sessions are left alone, including renamed sessions with the same launcher identity and shells restored by another tool. Check these before retrying. To avoid conflicts, let only one tool restore launcher-managed sessions.

## What gets saved

The timer scans every single-pane window in each local launcher session, including windows opened with custom bindings or ordinary `new-window`. The foreground process determines the agent independently of the session profile. Starting a chat manually in an existing shell works on the next successful check.

- For native Linux Codex, the open thread writer locks and rollout filenames must identify the same set of UUIDs. When a process holds several threads, the launcher checks the first line of each rollout for session metadata. It saves the single user conversation only if all other threads are verified subagents descended from it.
- For Claude Code, the local registration must match the foreground PID, process start time and directory, with a corresponding transcript on disk. These are version-dependent checks. Ambiguous IDs, unsupported layouts or a changing session set abort the scan and keep the last good save.
- Restoring calls `codex resume --cd DIRECTORY UUID` or `claude --resume UUID`. The current CLI settings apply. A saved interactive Zsh window uses the launcher's Zsh startup support. Yazi reopens in its directory. Other programs return as shells. Original startup flags, permission overrides, profile wrappers and old environment variables are never replayed.
- The launcher restores window order, explicit window names, active window, working directories and session identity. Window numbers are allocated by tmux. Split panes, grouped or linked windows, remote sessions, daemon-owned conversations without a verifiable local ID and arbitrary command replay are outside this version's scope. A shared daemon or an agent without a saved conversation may prevent a complete save. Check the service log if the saved time is unexpectedly old.
- The launcher can verify creation of tmux windows. Check the reopened CLI for authentication, missing history or permission prompts. History, in-flight commands, running turns and unsent input remain outside the snapshot.

Snapshot data is private to the user under `$XDG_STATE_HOME/tmux-agent-launcher/recovery` (default `~/.local/state/tmux-agent-launcher/recovery`). Paths, explicit labels and conversation IDs can be sensitive. The launcher stores no transcript, scrollback, process arguments, credentials or environment dump. It writes a mode-0600 file by atomic replacement. Deleting the underlying agent history makes that conversation unavailable.

## Troubleshooting and removal

```sh
systemctl --user status tmux-agent-launcher-save.timer
journalctl --user -u tmux-agent-launcher-save.service -n 20
systemctl --user disable --now tmux-agent-launcher-save.timer
```

Disable the timer before uninstall or rollback to a version without recovery. The optional units and saved data are managed separately from the binary installer.
