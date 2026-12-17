package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func validateWorkspace(sessions []savedSession) error {
	ids := map[string]bool{}
	identities := map[[2]string]bool{}
	names := map[string]bool{}
	for _, s := range sessions {
		key := [2]string{s.Profile, s.Project}
		if identities[key] || names[s.Name] || !profileID.MatchString(s.Profile) || !filepath.IsAbs(s.Project) || hasControl(s.Project) || s.Name == "" || hasControl(s.Name) {
			return fmt.Errorf("invalid or duplicate session identity")
		}
		identities[key], names[s.Name] = true, true
		active := 0
		for _, w := range s.Windows {
			if w.Active {
				active++
			}
			if !filepath.IsAbs(w.Directory) || hasControl(w.Directory) || hasControl(w.Name) {
				return fmt.Errorf("invalid saved window")
			}
			switch w.Agent {
			case "claude", "codex":
				if ids[w.Conversation] || !conversationID.MatchString(w.Conversation) {
					return fmt.Errorf("invalid or duplicate conversation")
				}
				ids[w.Conversation] = true
			case "", "yazi":
				if w.Conversation != "" {
					return fmt.Errorf("unexpected conversation")
				}
			default:
				return fmt.Errorf("unsupported saved program")
			}
		}
		if active != 1 {
			return fmt.Errorf("expected one active window")
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("no agent conversations")
	}
	return nil
}

// Build fresh argv from an allowlist. Never replay a stored command, prompt,
// profile startup wrapper, permission bypass, or old environment.
func (w savedWindow) resumeLaunch() (launchPayload, error) {
	p := launchPayload{Directory: w.Directory, Env: agentEnv(os.Environ(), nil)}
	switch w.Agent {
	case "codex":
		p.Command = []string{"codex", "resume", "--cd", w.Directory, w.Conversation}
	case "claude":
		p.Command = []string{"claude", "--resume", w.Conversation}
	case "yazi":
		p.Command = []string{"yazi"}
	case "":
		shell := os.Getenv("SHELL")
		if !filepath.IsAbs(shell) {
			shell = "/bin/sh"
		}
		p.Command = []string{shell, "-il"}
	default:
		return p, fmt.Errorf("unsupported saved program")
	}
	exe := p.Command[0]
	if w.Zsh && w.Agent != "" {
		p.Shell = "zsh"
		exe = p.Shell
	}
	if _, err := resolveExecutable(exe, p.Env, w.Directory); err != nil {
		return p, err
	}
	dir, err := canonicalDir(w.Directory)
	if err != nil || dir != w.Directory {
		return p, fmt.Errorf("window directory changed or missing: %q", w.Directory)
	}
	return p, nil
}

func (t Tmux) restoreSession(ctx context.Context, socket, self string, s savedSession) (Session, error) {
	lock, err := launcherLock(ctx, sessionIdentity(socket, s.Profile, s.Project, ""))
	if err != nil {
		return Session{}, err
	}
	defer lock.Close()
	live, err := t.sessions(ctx)
	if err != nil {
		return Session{}, err
	}
	if _, ok := findSession(live, s.Profile, s.Project, ""); ok {
		return Session{}, nil
	}
	project, err := canonicalDir(s.Project)
	if err != nil || project != s.Project {
		return Session{}, fmt.Errorf("project changed or missing")
	}
	launches := make([]launchPayload, len(s.Windows))
	for i, w := range s.Windows {
		launches[i], err = w.resumeLaunch()
		if err != nil {
			return Session{}, err
		}
	}
	session := Session{Name: s.Name, Profile: s.Profile, Project: s.Project}
	var active string
	for i, w := range s.Windows {
		args := []string{"new-window", "-dP", "-t", session.ID + ":"}
		if i == 0 {
			args = []string{"new-session", "-dP", "-s", strings.ReplaceAll(s.Name, "#", "##")}
		}
		args = append(args, "-F", "#{session_id} #{window_id}", "-c", strings.ReplaceAll(w.Directory, "#", "##"))
		if w.Name != "" {
			args = append(args, "-n", strings.ReplaceAll(w.Name, "#", "##"))
		}
		payload, err := prepareLaunch(launches[i], socket)
		if err != nil {
			return Session{}, err
		}
		result, err := t.output(ctx, append(args, self, "__run-agent", payload)...)
		if err != nil {
			os.RemoveAll(filepath.Dir(payload))
			return Session{}, err
		}
		sid, wid, ok := strings.Cut(result, " ")
		if !ok || !strings.HasPrefix(sid, "$") || !strings.HasPrefix(wid, "@") || i > 0 && sid != session.ID {
			return Session{}, fmt.Errorf("unexpected tmux window identity")
		}
		if i == 0 {
			session.ID = sid
			if err := t.markSession(ctx, session); err != nil {
				return Session{}, err
			}
		}
		if w.Active {
			active = wid
		}
	}
	_, err = t.output(ctx, "select-window", "-t", active)
	return session, err
}

func (t Tmux) openRestored(ctx context.Context, c Config, id string) error {
	child, err := t.attachCommand(ctx, id)
	if err != nil {
		return err
	}
	argv, err := terminalCommand(c, child)
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = agentEnv(os.Environ(), nil)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (t Tmux) restore(ctx context.Context, socket string, c Config, self string, w workspace, detached bool) (bool, error) {
	if err := validateWorkspace(w.Sessions); err != nil {
		return false, err
	}
	var failures []error
	complete := true
	for _, s := range w.Sessions {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		session, err := t.restoreSession(ctx, socket, self, s)
		switch {
		case err != nil:
			failures = append(failures, fmt.Errorf("%s: %w", s.Name, err))
		case session.ID == "":
			fmt.Println("Already live, skipped", s.Name)
			complete = false
		default:
			fmt.Println("Restored", s.Name)
			if !detached {
				if err := t.openRestored(ctx, c, session.ID); err != nil {
					failures = append(failures, fmt.Errorf("open %s: %w", s.Name, err))
				}
			}
		}
	}
	return complete && len(failures) == 0, errors.Join(failures...)
}
