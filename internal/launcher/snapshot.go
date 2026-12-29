package launcher

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Keep only restart data. In particular, launch payloads contain the caller's
// environment and must never be persisted here.
type savedWindow struct {
	Directory, Name, Agent, Conversation string
	Active, Zsh                          bool
}
type savedSession struct {
	Name, Profile, Project string
	Windows                []savedWindow
}
type workspace struct {
	ID       uint64
	Saved    time.Time
	Server   string
	Sessions []savedSession
}

func (w workspace) label() string {
	n := 0
	for _, s := range w.Sessions {
		for _, p := range s.Windows {
			if p.Conversation != "" {
				n++
			}
		}
	}
	return fmt.Sprintf("#%d · %s · %d sessions · %d chats", w.ID, w.Saved.Local().Format("2006-01-02 15:04"), len(w.Sessions), n)
}

// Each departed server gets one protected workspace, outside normal rotation.
// A read can infer the transition before the first timer tick after a reboot.
type recoveryLog struct {
	Version int
	Serial  uint64
	Current *workspace
	Pending []workspace
	Older   []workspace
}

func (l *recoveryLog) observe(server string) {
	if l.Current != nil && l.Current.Server != server {
		l.Pending = append([]workspace{*l.Current}, l.Pending...)
		l.Current = nil
	}
}
func (l *recoveryLog) record(server string, sessions []savedSession) bool {
	if server == "" || len(sessions) == 0 {
		return false
	}
	l.observe(server)
	if l.Current != nil {
		if reflect.DeepEqual(l.Current.Sessions, sessions) {
			return false
		}
		l.archive(*l.Current)
	}
	l.Serial++
	l.Current = &workspace{ID: l.Serial, Saved: time.Now().UTC(), Server: server, Sessions: sessions}
	return true
}
func (l *recoveryLog) archive(w workspace) {
	l.Older = append([]workspace{w}, l.Older...)
	l.Older = l.Older[:min(9, len(l.Older))]
}
func (l recoveryLog) selectWorkspace(id uint64) (workspace, error) {
	for _, w := range l.Pending {
		if id == 0 || id == w.ID {
			return w, nil
		}
	}
	if l.Current != nil && (id == 0 || id == l.Current.ID) {
		return *l.Current, nil
	}
	for _, w := range l.Older {
		if id == w.ID {
			return w, nil
		}
	}
	return workspace{}, fmt.Errorf("no matching workspace; run snapshots to list saved IDs")
}

func recoveryPath(socket string) (string, error) {
	machine, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(strings.TrimSpace(string(machine)) + "\x00" + socket))
	return filepath.Join(xdgPath("XDG_STATE_HOME", ".local/state"), "tmux-agent-launcher", "recovery", fmt.Sprintf("%x.json", key)), nil
}

func readRecovery(path string) (recoveryLog, error) {
	var log recoveryLog
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return recoveryLog{Version: 1}, nil
	}
	if err != nil {
		return log, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return log, fmt.Errorf("expected private recovery file %s", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return log, err
	}
	if err := json.Unmarshal(b, &log); err != nil {
		return log, err
	}
	if log.Version != 1 {
		return log, fmt.Errorf("unknown recovery data version %d", log.Version)
	}
	return log, nil
}

func (l recoveryLog) write(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".workspace-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(l); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// The picker never waits on a writer or holds a lock while awaiting selection.
func (t Tmux) pendingRecovery(ctx context.Context) ([]workspace, error) {
	socket, err := t.socketIdentity()
	if err != nil {
		return nil, err
	}
	path, err := recoveryPath(socket)
	if err != nil {
		return nil, err
	}
	log, err := readRecovery(path)
	if err != nil {
		return nil, err
	}
	if log.Current == nil {
		return log.Pending, nil
	}
	server, err := t.serverID(ctx)
	if err != nil {
		return nil, err
	}
	log.observe(server)
	return log.Pending, nil
}

func (t Tmux) recovery(ctx context.Context, action string, id uint64, detached bool, c Config, self string) error {
	// Even under a minimal service locale, preserve tabs in tmux formats.
	t.Prefix = append([]string{"-u"}, t.Prefix...)
	socket, err := t.socketIdentity()
	if err != nil {
		return err
	}
	path, err := recoveryPath(socket)
	if err != nil {
		return err
	}
	lock, err := launcherLock(ctx, "recovery\x00"+path)
	if err != nil {
		return err
	}
	defer lock.Close()
	log, err := readRecovery(path)
	if err != nil {
		return err
	}
	server, err := t.serverID(ctx)
	if err != nil {
		return err
	}
	log.observe(server)
	switch action {
	case "save":
		if server == "" {
			return nil
		}
		sessions, err := t.capture(ctx, server)
		if err != nil {
			return err
		}
		if !log.record(server, sessions) {
			return nil
		}
	case "snapshots":
		for _, w := range log.Pending {
			fmt.Println("protected", w.label())
		}
		if log.Current != nil {
			fmt.Println("current", log.Current.label())
		}
		for _, w := range log.Older {
			fmt.Println("history", w.label())
		}
		return nil
	case "restore", "discard":
		if action == "discard" && id == 0 {
			return fmt.Errorf("discard requires --snapshot ID")
		}
		w, err := log.selectWorkspace(id)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(log.Pending, func(p workspace) bool { return p.ID == w.ID })
		if action == "restore" {
			complete, err := t.restore(ctx, socket, c, self, w, detached)
			if err != nil || !complete || i < 0 {
				return err
			}
			// A second restart may precede the next timer tick. Keep the
			// recovered workspace eligible for protection in that interval.
			if log.Current == nil {
				w.Server, err = t.serverID(ctx)
				if err != nil {
					return err
				}
				if w.Server == "" {
					return fmt.Errorf("tmux exited during restore")
				}
				log.Current = &w
			} else {
				log.archive(w)
			}
		} else if i < 0 {
			return fmt.Errorf("only protected snapshots can be discarded")
		}
		log.Pending = slices.Delete(log.Pending, i, i+1)
	default:
		return fmt.Errorf("unknown recovery action %q", action)
	}
	return log.write(path)
}
