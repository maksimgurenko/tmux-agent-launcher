package launcher

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	chatA = "00000000-0000-4000-8000-000000000001"
	chatB = "00000000-0000-4000-8000-000000000002"
	chatC = "00000000-0000-4000-8000-000000000003"
	chatD = "00000000-0000-4000-8000-000000000004"
)

func exampleWorkspace(name string) []savedSession {
	return []savedSession{{Profile: "codex", Name: name, Project: "/example", Windows: []savedWindow{{Directory: "/example", Active: true, Agent: "codex", Conversation: chatA}}}}
}

func TestRecoveryRotation(t *testing.T) {
	log := recoveryLog{Version: 1}
	if !log.record("A", exampleWorkspace("first")) || log.record("A", exampleWorkspace("first")) || log.record("A", nil) {
		t.Fatal("unexpected write")
	}
	log.observe("")
	if len(log.Pending) != 1 || log.Current != nil {
		t.Fatal("missing server must protect prior save")
	}
	for i := 0; i < 30; i++ {
		log.record("B", exampleWorkspace(fmt.Sprint(i)))
	}
	if log.Serial != 31 || len(log.Older) != 9 || len(log.Pending) != 1 || log.Pending[0].ID != 1 {
		t.Fatalf("lost protected data or incorrect rotation: %+v", log)
	}
	log.record("C", exampleWorkspace("third"))
	for id, want := range map[uint64]uint64{0: 31, 1: 1, 31: 31, 32: 32, 30: 30} {
		w, err := log.selectWorkspace(id)
		if err != nil || w.ID != want {
			t.Fatalf("wanted %d, got %d: %v", want, w.ID, err)
		}
	}
	if _, err := log.selectWorkspace(2); err == nil {
		t.Fatal("found evicted snapshot")
	}
}

func TestRecoveryRejectsUntrustedData(t *testing.T) {
	for _, bad := range []savedWindow{
		{Directory: "/example", Active: true, Agent: "sh", Conversation: chatA},
		{Directory: "/example", Active: true, Agent: "codex", Conversation: "--last"},
		{Directory: "relative", Active: true, Agent: "claude", Conversation: chatA},
	} {
		s := exampleWorkspace("bad")
		s[0].Windows[0] = bad
		if validateWorkspace(s) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	path := filepath.Join(t.TempDir(), "log.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRecovery(path); err == nil {
		t.Fatal("accepted corrupt recovery log")
	}
}

func writeFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryAgentIdentity(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	pid := fmt.Sprint(os.Getpid())
	for i, path := range []string{"thread-writer-locks/" + chatA + ".lock", "sessions/2025/01/01/rollout-date-" + chatA + ".jsonl", "thread-writer-locks/" + chatB + ".lock"} {
		f, err := openFixture(t, filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		got, err := codexConversation(pid)
		if i == 1 {
			if err != nil || got != chatA {
				t.Fatalf("missing verified ID: %q %v", got, err)
			}
		} else if err == nil {
			t.Fatal("accepted missing or ambiguous identity")
		}
	}
	writeFixture(t, filepath.Join(root, "sessions", pid+".json"), []byte(fmt.Sprintf(`{"pid":%s,"procStart":"42","sessionId":"%s","cwd":"/example"}`, pid, chatC)))
	writeFixture(t, filepath.Join(root, "projects", "example", chatC+".jsonl"), nil)
	if _, err := claudeConversation(pid, "41", "/example"); err == nil {
		t.Fatal("accepted reused PID")
	}
	if id, err := claudeConversation(pid, "42", "/example"); err != nil || id != chatC {
		t.Fatal(id, err)
	}
}

func openFixture(t *testing.T, path string) (*os.File, error) {
	writeFixture(t, path, nil)
	return os.Open(path)
}

func rolloutHeader(id, source, parent string) []byte {
	return []byte(fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"thread_source":%q,"parent_thread_id":%q}}`+"\n", id, source, parent))
}

func TestRecoveryCodexSubagents(t *testing.T) {
	user := rolloutHeader(chatB, "user", "")
	child := rolloutHeader(chatA, "subagent", chatB)
	for _, tc := range []struct {
		name    string
		a, b, c []byte
		want    string
	}{
		{"siblings", child, user, rolloutHeader(chatC, "subagent", chatB), chatB},
		{"nested", child, user, rolloutHeader(chatC, "subagent", chatA), chatB},
		{"two users", rolloutHeader(chatA, "user", ""), user, nil, ""},
		{"orphan", rolloutHeader(chatA, "subagent", chatC), user, nil, ""},
		{"cycle", rolloutHeader(chatA, "subagent", chatC), user, rolloutHeader(chatC, "subagent", chatA), ""},
		{"wrong id", rolloutHeader(chatC, "subagent", chatB), user, nil, ""},
		{"unknown source", rolloutHeader(chatA, "other", chatB), user, nil, ""},
		{"invalid metadata", []byte("bad\n"), user, nil, ""},
		{"no user", child, rolloutHeader(chatB, "subagent", chatA), nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("CODEX_HOME", root)
			for id, header := range map[string][]byte{chatA: tc.a, chatB: tc.b, chatC: tc.c} {
				if header == nil {
					continue
				}
				for path, data := range map[string][]byte{
					"thread-writer-locks/" + id + ".lock":    nil,
					"sessions/rollout-date-" + id + ".jsonl": header,
				} {
					name := filepath.Join(root, path)
					writeFixture(t, name, data)
					f, err := os.Open(name)
					if err != nil {
						t.Fatal(err)
					}
					defer f.Close()
				}
			}
			got, err := codexConversation(fmt.Sprint(os.Getpid()))
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("got %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestRecoveryAcrossServers(t *testing.T) {
	tm := disposableTmux(t)
	ctx := context.Background()
	root := t.TempDir()
	dir := filepath.Join(root, "project #1; $literal")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("CODEX_HOME", root)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("RECOVERY_TEST_SECRET", "do-not-persist")
	t.Setenv("LANG", "C.UTF-8")
	t.Setenv("LC_ALL", "C.UTF-8")
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	// Use copies of sleep with real foreground PIDs, tty ownership and open FDs.
	sleep, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude"} {
		writeFixture(t, filepath.Join(root, name), sleep)
	}
	mux := func(args ...string) string {
		t.Helper()
		result, err := tm.output(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	cli := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(testLauncher, append(args, "--tmux-socket", tm.Prefix[1])...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s %v", args, out, err)
		}
		return string(out)
	}
	script := `exec "$HOME/codex" 90 3<"$HOME/thread-writer-locks/$1.lock" 4<"$HOME/sessions/rollout-date-$1.jsonl"`
	// The first Codex process owns a user thread and a subagent simultaneously.
	for id, header := range map[string][]byte{
		chatA: rolloutHeader(chatA, "user", ""),
		chatB: nil,
		chatD: rolloutHeader(chatD, "subagent", chatA),
	} {
		writeFixture(t, filepath.Join(root, "thread-writer-locks", id+".lock"), nil)
		writeFixture(t, filepath.Join(root, "sessions", "rollout-date-"+id+".jsonl"), header)
	}
	withChild := script + ` 5<"$HOME/thread-writer-locks/$2.lock" 6<"$HOME/sessions/rollout-date-$2.jsonl"`
	c := defaults()
	c.Profiles["custom"] = Profile{Command: []string{"/bin/sh", "-c", withChild, "fixture", chatA, chatD}}
	s, err := tm.ensure(ctx, c, "custom", dir, testLauncher)
	if err != nil {
		t.Fatal(err)
	}
	// Additional manual windows have no per-pane launcher metadata.
	mux("new-window", "-t", s.ID+":", "-n", "two", "-c", dir, "/bin/sh", "-c", script, "fixture", chatB)
	pid := mux("new-window", "-dP", "-F", "#{pane_pid}", "-t", s.ID+":", "-c", dir, filepath.Join(root, "claude"), "90")
	proc, err := readProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "sessions", pid+".json"), []byte(fmt.Sprintf(`{"pid":%s,"procStart":"%s","sessionId":"%s","cwd":%q}`, pid, proc.start, chatC, dir)))
	writeFixture(t, filepath.Join(root, "projects", "example", chatC+".jsonl"), nil)
	mux("new-session", "-d", "-s", "unrelated", "/bin/sleep", "90")
	waitFor := func(check func() bool) {
		t.Helper()
		for i := 0; i < 150; i++ {
			if check() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for tmux fixture")
	}
	waitFor(func() bool {
		return mux("list-panes", "-s", "-t", s.ID, "-F", "#{pane_current_command}") == "codex\ncodex\nclaude"
	})
	cli("save")
	cli("save")
	path, err := recoveryPath(tm.Prefix[1])
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "do-not-persist") || strings.Contains(string(b), "unrelated") {
		t.Fatalf("unexpected snapshot: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot permissions: %v", err)
	}
	log, err := readRecovery(path)
	if err != nil || log.Serial != 1 || len(log.Current.Sessions) != 1 || len(log.Current.Sessions[0].Windows) != 3 {
		t.Fatalf("snapshot %+v %v", log, err)
	}
	mux("kill-server")
	waitFor(func() bool { id, err := tm.serverID(ctx); return id == "" && err == nil })
	cli("save")
	if got := cli("snapshots"); !strings.Contains(got, "protected #1") {
		t.Fatal(got)
	}
	mux("new-session", "-d", "-s", "unrelated", "/bin/sleep", "90")
	cli("save")
	if after, _ := os.ReadFile(path); string(b) != string(after) {
		t.Fatal("replaced snapshot on empty startup")
	}
	for _, name := range []string{"codex", "claude"} {
		path := filepath.Join(root, name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		writeFixture(t, path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/$TMUX_PANE.args\"\nexec /bin/sleep 90\n"))
	}
	writeFixture(t, filepath.Join(root, "rofi"), []byte("#!/bin/sh\ncat > \"$HOME/menu\"\necho 0\n"))
	writeFixture(t, filepath.Join(root, "kitty"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/attached\"\n"))
	cli("--picker", "rofi")
	if !strings.Contains(waitProof(t, filepath.Join(root, "menu")), "Restore previous workspace #1") {
		t.Fatal("missing restore action")
	}
	if !strings.Contains(waitProof(t, filepath.Join(root, "attached")), "attach-session") {
		t.Fatal("did not open terminal")
	}
	live, err := tm.sessions(ctx)
	if err != nil || len(live) != 1 || live[0].Project != dir || live[0].Profile != "custom" {
		t.Fatalf("restore ownership: %+v %v", live, err)
	}
	panes := strings.Split(mux("list-panes", "-s", "-t", live[0].ID, "-F", "#{pane_id}"), "\n")
	if len(panes) != 3 {
		t.Fatalf("restored %v", panes)
	}
	if got := mux("display-message", "-p", "-t", live[0].ID, "#{window_name}"); got != "two" {
		t.Fatalf("active window: %q", got)
	}
	for i, id := range []string{chatA, chatB, chatC} {
		got := waitProof(t, filepath.Join(root, panes[i]+".args"))
		want := "resume\n--cd\n" + dir + "\n" + id + "\n"
		if i == 2 {
			want = "--resume\n" + id + "\n"
		}
		if got != want {
			t.Fatalf("expected %q, got %q", want, got)
		}
	}
	if got := cli("restore", "--detached", "--snapshot", "1"); !strings.Contains(got, "skipped") {
		t.Fatal(got)
	}
	if got := cli("snapshots"); strings.Contains(got, "protected") {
		t.Fatal(got)
	}
}

func TestRecoveryHeldOnConflictAndFailure(t *testing.T) {
	tm := disposableTmux(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ctx := context.Background()
	path, err := recoveryPath(tm.Prefix[1])
	if err != nil {
		t.Fatal(err)
	}
	s := exampleWorkspace("prior")
	s[0].Project = t.TempDir()
	s[0].Windows[0].Directory = filepath.Join(s[0].Project, "missing")
	log := recoveryLog{Version: 1}
	log.record("prior-server", s)
	if err := log.write(path); err != nil {
		t.Fatal(err)
	}
	act := func(action string, id uint64) error {
		return tm.recovery(ctx, action, id, true, defaults(), testLauncher)
	}
	if act("restore", 0) == nil {
		t.Fatal("restored missing directory")
	}
	cfg := defaults()
	cfg.Profiles["codex"] = Profile{Command: []string{"/bin/sleep", "90"}}
	if _, err := tm.ensure(ctx, cfg, "codex", s[0].Project, testLauncher); err != nil {
		t.Fatal(err)
	}
	if err := act("restore", 0); err != nil {
		t.Fatal(err)
	}
	if act("discard", 0) == nil || act("discard", 99) == nil {
		t.Fatal("discard accepted a missing or incorrect ID")
	}
	if pending, err := tm.pendingRecovery(ctx); err != nil || len(pending) != 1 {
		t.Fatalf("lost prior save: %v %v", pending, err)
	}
	if err := act("discard", 1); err != nil {
		t.Fatal(err)
	}
	if pending, err := tm.pendingRecovery(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("discard failed: %v %v", pending, err)
	}
}

func TestRecoveryInteractiveZsh(t *testing.T) {
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("no zsh")
	}
	tm := shellFixtureTmux(t)
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("ZDOTDIR", root)
	t.Setenv("CODEX_HOME", root)
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("TERM", "xterm-256color")
	writeFixture(t, filepath.Join(root, ".zshenv"), []byte("skip_global_compinit=1\n"))
	writeFixture(t, filepath.Join(root, ".zshrc"), []byte("PROMPT='ready> '\n"))
	sleep, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "codex"), sleep)
	writeFixture(t, filepath.Join(root, "thread-writer-locks", chatA+".lock"), nil)
	writeFixture(t, filepath.Join(root, "sessions", "rollout-date-"+chatA+".jsonl"), nil)
	c := defaults()
	c.Profiles["fixture"] = Profile{Command: []string{"/bin/sleep", "90"}}
	s, err := tm.ensure(ctx, c, "fixture", root, testLauncher)
	if err != nil {
		t.Fatal(err)
	}
	// An ordinary new-window with an interactive shell, then a manually typed agent.
	pane, err := tm.output(ctx, "new-window", "-P", "-F", "#{pane_id}", "-t", s.ID+":", "-c", root, "zsh", "-il")
	if err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf("codex 90 3<thread-writer-locks/%s.lock 4<sessions/rollout-date-%s.jsonl", chatA, chatA)
	if _, err := tm.output(ctx, "send-keys", "-t", pane, line, "Enter"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		if out, _ := tm.output(ctx, "display-message", "-p", "-t", pane, "#{pane_current_command}"); out == "codex" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tm.recovery(ctx, "save", 0, false, c, testLauncher); err != nil {
		t.Fatal(err)
	}
	path, err := recoveryPath(tm.Prefix[1])
	if err != nil {
		t.Fatal(err)
	}
	log, err := readRecovery(path)
	if err != nil || log.Current == nil || len(log.Current.Sessions[0].Windows) != 2 || !log.Current.Sessions[0].Windows[1].Zsh {
		t.Fatalf("missing interactive conversation: %+v %v", log.Current, err)
	}
	stopRecoveryServer(t, tm)
	if err := os.Remove(filepath.Join(root, "codex")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, "codex"), []byte("#!/bin/sh\necho \"$@\" > \"$HOME/proof\"\n"))
	if err := tm.recovery(ctx, "restore", 0, true, c, testLauncher); err != nil {
		t.Fatal(err)
	}
	if got := waitProof(t, filepath.Join(root, "proof")); got != "resume --cd "+root+" "+chatA+"\n" {
		t.Fatal(got)
	}
	stopRecoveryServer(t, tm)
	if pending, err := tm.pendingRecovery(ctx); err != nil || len(pending) != 1 {
		t.Fatalf("lost workspace on immediate second restart: %v %v", pending, err)
	}
}

func stopRecoveryServer(t *testing.T, tm Tmux) {
	t.Helper()
	ctx := context.Background()
	if _, err := tm.output(ctx, "kill-server"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if id, err := tm.serverID(ctx); err == nil && id == "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("tmux server did not exit")
}
