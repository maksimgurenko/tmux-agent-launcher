package launcher

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

var conversationID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type processInfo struct{ tty, foreground, start string }

func readProcess(pid string) (processInfo, error) {
	n, err := strconv.Atoi(pid)
	if err != nil || n < 1 {
		return processInfo{}, fmt.Errorf("invalid foreground process")
	}
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return processInfo{}, err
	}
	// comm can contain spaces and parentheses. Fields 7, 8, 22 follow comm (2).
	fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(fields) < 20 {
		return processInfo{}, fmt.Errorf("short process stat")
	}
	return processInfo{fields[4], fields[5], fields[19]}, nil
}

func (t Tmux) serverID(ctx context.Context) (string, error) {
	b, err := t.command(ctx, "list-sessions", "-F", "#{pid}").CombinedOutput()
	if err != nil {
		msg := string(b)
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "No such file or directory") {
			return "", nil
		}
		return "", fmt.Errorf("identify tmux server: %w %s", err, strings.TrimSpace(msg))
	}
	pid, _, _ := strings.Cut(string(b), "\n")
	proc, err := readProcess(pid)
	if err != nil {
		return "", err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(boot)) + ":" + pid + ":" + proc.start, nil
}

func agentHome(variable, fallback string) string {
	path := xdgPath(variable, fallback)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

func codexConversation(pid string) (string, error) {
	root := agentHome("CODEX_HOME", ".codex")
	dir := "/proc/" + pid + "/fd"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	locks := make(map[string]bool)
	rollouts := make(map[string]string)
	for _, e := range entries {
		path, err := os.Readlink(filepath.Join(dir, e.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		name := filepath.Base(path)
		switch {
		case filepath.Dir(path) == filepath.Join(root, "thread-writer-locks") && strings.HasSuffix(name, ".lock"):
			id := strings.TrimSuffix(name, ".lock")
			locks[id] = true
		case strings.HasPrefix(path, filepath.Join(root, "sessions")+"/") && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl"):
			stem := strings.TrimSuffix(name, ".jsonl")
			if len(stem) < 36 {
				return "", fmt.Errorf("unknown Codex rollout format")
			}
			id := stem[len(stem)-36:]
			if previous, ok := rollouts[id]; ok && previous != path {
				return "", fmt.Errorf("conflicting Codex rollout paths")
			}
			rollouts[id] = path
		}
	}
	if len(locks) == 0 || len(locks) != len(rollouts) {
		return "", fmt.Errorf("no verified Codex conversation")
	}
	for id := range locks {
		if !conversationID.MatchString(id) || rollouts[id] == "" {
			return "", fmt.Errorf("unmatched Codex writer")
		}
		if len(locks) == 1 {
			return id, nil
		}
	}
	return codexUserThread(rollouts)
}

// A Codex process can hold writer locks for a whole tree of subagents.
// Only resume the unique user thread if every other thread leads back to it.
func codexUserThread(rollouts map[string]string) (string, error) {
	var user string
	parents := make(map[string]string)
	for id, path := range rollouts {
		parent, err := codexParent(path, id)
		if err != nil {
			return "", err
		}
		if parent != "" {
			parents[id] = parent
		} else if user != "" {
			return "", fmt.Errorf("multiple Codex user threads")
		} else {
			user = id
		}
	}
	if user == "" {
		return "", fmt.Errorf("no Codex user thread")
	}
	for id := range parents {
		for steps := 0; id != user; steps++ {
			if steps >= len(parents) || parents[id] == "" {
				return "", fmt.Errorf("unverified Codex subagent ancestry")
			}
			id = parents[id]
		}
	}
	return user, nil
}

// Read only the bounded session header. Never include transcript data in errors.
func codexParent(path, id string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("invalid Codex rollout file")
	}
	var header struct {
		Type    string `json:"type"`
		Payload struct {
			ID     string `json:"id"`
			Source string `json:"thread_source"`
			Parent string `json:"parent_thread_id"`
		} `json:"payload"`
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 1<<20)
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session_meta" || header.Payload.ID != id {
		return "", fmt.Errorf("invalid Codex session metadata")
	}
	meta := header.Payload
	if meta.Source == "user" && meta.Parent == "" {
		return "", nil
	}
	if meta.Source == "subagent" && conversationID.MatchString(meta.Parent) {
		return meta.Parent, nil
	}
	return "", fmt.Errorf("unverified Codex thread source")
}

func claudeConversation(pid, start, cwd string) (string, error) {
	root := agentHome("CLAUDE_CONFIG_DIR", ".claude")
	data, err := os.ReadFile(filepath.Join(root, "sessions", pid+".json"))
	if err != nil {
		return "", err
	}
	var reg struct {
		PID                       int
		ProcStart, SessionID, Cwd string
	}
	if err := json.Unmarshal(data, &reg); err != nil {
		return "", err
	}
	if strconv.Itoa(reg.PID) != pid || reg.ProcStart != start || reg.Cwd != cwd || !conversationID.MatchString(reg.SessionID) {
		return "", fmt.Errorf("stale Claude Code session")
	}
	projects := filepath.Join(root, "projects")
	entries, err := os.ReadDir(projects)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if st, err := os.Stat(filepath.Join(projects, e.Name(), reg.SessionID+".jsonl")); err == nil && st.Mode().IsRegular() {
			return reg.SessionID, nil
		}
	}
	return "", fmt.Errorf("missing Claude Code transcript")
}

func executableName(pid string) (string, error) {
	path, err := os.Readlink("/proc/" + pid + "/exe")
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(filepath.Base(path), " (deleted)"), nil
}

func (w *savedWindow) identify(panePID, command string) error {
	switch command {
	case "codex", "claude", "yazi":
		w.Agent = command
	default:
		// Preserve this window as a shell. Never replay arbitrary programs.
		return nil
	}
	shell, err := readProcess(panePID)
	if err != nil {
		return err
	}
	pid := shell.foreground
	proc, err := readProcess(pid)
	if err != nil {
		return err
	}
	exe, err := executableName(pid)
	if err != nil || exe != command || proc.tty != shell.tty || proc.foreground != pid {
		return fmt.Errorf("cannot confirm foreground %s process", command)
	}
	parent, err := executableName(panePID)
	if err != nil {
		return err
	}
	w.Zsh = parent == "zsh"
	switch command {
	case "codex":
		w.Conversation, err = codexConversation(pid)
	case "claude":
		w.Conversation, err = claudeConversation(pid, proc.start, w.Directory)
	}
	if err != nil {
		return err
	}
	if after, err := readProcess(pid); err != nil || after != proc {
		return fmt.Errorf("agent changed during save")
	}
	if after, err := readProcess(panePID); err != nil || after != shell {
		return fmt.Errorf("foreground process changed during save")
	}
	return nil
}

const paneFormat = "#{session_id}\t#{pane_id}\t#{window_index}\t#{window_active}\t#{window_linked}\t#{session_grouped}\t#{window_panes}\t#{pane_pid}\t#{pane_current_command}\t#{pane_current_path}\t#{?automatic-rename,,#{window_name}}"

func (t Tmux) capture(ctx context.Context, server string) ([]savedSession, error) {
	sessions, err := t.sessions(ctx)
	if err != nil {
		return nil, err
	}
	var saved []savedSession
	agents := 0
	for _, s := range sessions {
		if s.Host != "" || strings.HasPrefix(s.Name, "/@ssh/") {
			continue
		}
		// A legacy name alone permits attachment but never authorizes capture.
		owner, err := t.output(ctx, "show-options", "-qv", "-t", s.ID, ownerKey)
		if err != nil {
			return nil, err
		}
		if owner != ownerValue {
			continue
		}
		rows := func() (string, error) { return t.output(ctx, "list-panes", "-s", "-t", s.ID, "-F", paneFormat) }
		before, err := rows()
		if err != nil {
			return nil, err
		}
		workspaceSession := savedSession{Name: s.Name, Profile: s.Profile, Project: s.Project}
		for _, line := range strings.Split(before, "\n") {
			f := strings.Split(line, "\t")
			if len(f) != 11 || f[0] != s.ID {
				return nil, fmt.Errorf("unexpected tmux pane format")
			}
			if f[4] != "0" || f[5] != "0" || f[6] != "1" {
				return nil, fmt.Errorf("cannot save grouped, linked or split window %s", f[1])
			}
			w := savedWindow{Directory: f[9], Name: f[10], Active: f[3] == "1"}
			if err := w.identify(f[7], f[8]); err != nil {
				return nil, fmt.Errorf("pane %s: %w", f[1], err)
			}
			if w.Conversation != "" {
				agents++
			}
			workspaceSession.Windows = append(workspaceSession.Windows, w)
		}
		if after, err := rows(); err != nil || after != before {
			return nil, fmt.Errorf("layout changed during save")
		}
		saved = append(saved, workspaceSession)
	}
	if agents == 0 {
		return nil, nil
	}
	if later, err := t.sessions(ctx); err != nil || !slices.Equal(sessions, later) {
		return nil, fmt.Errorf("sessions changed during save")
	}
	if later, err := t.serverID(ctx); err != nil || later != server {
		return nil, fmt.Errorf("tmux server changed during save")
	}
	if err := validateWorkspace(saved); err != nil {
		return nil, err
	}
	return saved, nil
}
