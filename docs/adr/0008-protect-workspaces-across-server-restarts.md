---
status: accepted
---

# Protect local workspaces across tmux restarts

This extends [live session scope](0002-live-session-scope.md) with opt-in recovery of conversations observed in launcher-owned sessions. The launcher does not index general chat history.

A systemd user timer samples foreground processes even without a client or status bar. Window-creation events alone miss an agent started later in an ordinary shell. A directory may have several active conversations, so restore always requires an exact agent ID. Fixed resume commands avoid storing arbitrary commands or sensitive launch payloads.

The canonical socket and machine identify a recovery log. The boot ID, tmux server PID and process start time distinguish successive servers on the same socket. A new server moves the previous workspace outside the ten-save rotation. Readers infer this transition before the first write, including when there is no server. Protected saves remain available until explicitly restored or discarded.

Saving and restoring serialize per log. Restoring also takes the normal per-session lock and rechecks the live identity before creation. An existing session takes precedence. Partial restores keep the protected save and leave any newly running windows intact. Users can inspect conflicts without risking live work.
