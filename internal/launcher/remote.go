package launcher

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type FolderService struct {
	Listen   string `toml:"listen"`
	Port     int    `toml:"port"`
	TokenEnv string `toml:"token_env"`
}

type Peer struct {
	Name            string   `toml:"name"`
	Host            string   `toml:"host"`
	SearchPort      int      `toml:"search_port"`
	SearchTokenEnv  string   `toml:"search_token_env"`
	SearchTokenFile string   `toml:"search_token_file"`
	Endpoint        string   `toml:"codex_endpoint"`
	CodexTokenEnv   string   `toml:"codex_token_env"`
	CodexTokenFile  string   `toml:"codex_token_file"`
	Profile         string   `toml:"profile"`
	Transport       string   `toml:"transport"`
	SSHCommand      []string `toml:"ssh_command"`
}

// Peer transports. Codex runs the local TUI against a remote app server; SSH
// runs the profile command on the peer inside a persistent tmux session.
const (
	transportCodex = "codex"
	transportSSH   = "ssh"
)

func (p Peer) ssh() bool { return p.Transport == transportSSH }

// sshPrefix is the local argv that precedes the destination, such as a wrapper
// or ssh with options. The launcher appends -t -- HOST REMOTE-COMMAND.
func (p Peer) sshPrefix() []string {
	if len(p.SSHCommand) == 0 {
		return []string{"ssh"}
	}
	return p.SSHCommand
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var dnsName = regexp.MustCompile(`^[a-zA-Z0-9_-]+([.][a-zA-Z0-9_-]+)*[.]?$`)

func validHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == ""
	}
	return dnsName.MatchString(host)
}

func validPort(port int) bool { return port > 0 && port <= 65535 }

func (c Config) validateRemote() error {
	if s := c.FolderService; s != nil {
		if !validHost(s.Listen) || !validPort(s.Port) || !envName.MatchString(s.TokenEnv) {
			return fmt.Errorf("folder_service requires a listen host, port (1-65535) and token_env variable name")
		}
	}
	seen := map[[2]string]bool{}
	for _, p := range c.Peers {
		if strings.TrimSpace(p.Name) == "" || hasControl(p.Name) || !validHost(p.Host) || !validPort(p.SearchPort) {
			return fmt.Errorf("peer requires a display name, host and search_port (1-65535)")
		}
		identity := [2]string{p.Host, p.profileID()}
		if seen[identity] {
			return fmt.Errorf("duplicate peer host %q for profile %q", p.Host, p.profileID())
		}
		seen[identity] = true
		if p.Transport != "" && p.Transport != transportCodex && !p.ssh() {
			return fmt.Errorf("peer %s: transport must be codex or ssh", p.Host)
		}
		if !envName.MatchString(p.SearchTokenEnv) {
			return fmt.Errorf("peer %s requires a search_token_env variable name", p.Host)
		}
		if p.ssh() {
			if p.Endpoint != "" || p.CodexTokenEnv != "" || p.CodexTokenFile != "" {
				return fmt.Errorf("peer %s: SSH transport does not use codex_endpoint or Codex tokens", p.Host)
			}
			if strings.HasPrefix(p.Host, "-") {
				return fmt.Errorf("peer %s: invalid SSH host", p.Host)
			}
			if len(p.SSHCommand) > 0 && strings.TrimSpace(p.SSHCommand[0]) == "" {
				return fmt.Errorf("peer %s: ssh_command needs an executable", p.Host)
			}
		} else if len(p.SSHCommand) > 0 {
			return fmt.Errorf("peer %s: ssh_command requires transport = \"ssh\"", p.Host)
		} else if err := p.validateCodex(); err != nil {
			return err
		}
		if p.Profile != "" && !profileID.MatchString(p.Profile) {
			return fmt.Errorf("peer %s: invalid profile ID", p.Host)
		}
	}
	return nil
}

func (p Peer) validateCodex() error {
	if !envName.MatchString(p.CodexTokenEnv) {
		return fmt.Errorf("peer %s requires a codex_token_env variable name", p.Host)
	}
	u, err := url.Parse(p.Endpoint)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || !validHost(u.Hostname()) || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("peer %s requires a ws:// or wss:// Codex endpoint with an explicit port", p.Host)
	}
	port, _ := strconv.Atoi(u.Port())
	if !validPort(port) {
		return fmt.Errorf("peer %s requires an explicit Codex endpoint port (1-65535)", p.Host)
	}
	return nil
}

func (p Peer) profileID() string {
	if p.Profile == "" {
		return "codex"
	}
	return p.Profile
}

// sshCommand opens an ordinary tmux session on the peer running command in
// project. -A reattaches it after a dropped connection. The session records
// the launcher's metadata, so the peer's own launcher and key bindings treat it
// as that profile's session for the project.
func (p Peer) sshCommand(name, profile, project string, command []string) []string {
	// -s and -c are tmux formats. Escape every # so path contents stay literal.
	// -u: a non-interactive SSH command usually has no locale, and tmux would
	// otherwise draw every non-ASCII character as an underscore.
	start := append([]string{"tmux", "-u", "new-session", "-A", "-s", strings.ReplaceAll(name, "#", "##"),
		"-c", strings.ReplaceAll(project, "#", "##"), "--"}, command...)
	parts := [][]string{start,
		{"set-option", "@tmux_agent_profile", profile},
		{"set-option", "@tmux_agent_project", project},
		{"set-option", ownerKey, ownerValue}}
	quoted := make([]string, len(parts))
	for i, part := range parts {
		words := make([]string, len(part))
		for j, word := range part {
			words[j] = shellQuote(word)
		}
		quoted[i] = strings.Join(words, " ")
	}
	// The peer's login shell receives one string; \; separates tmux commands.
	return append(append([]string{}, p.sshPrefix()...), "-t", "--", p.Host, "exec "+strings.Join(quoted, " \\; "))
}

// sshLaunch prepares a terminal that attaches the peer's session directly.
// Nothing runs in local tmux, so the peer's windows and prefix work normally.
func sshLaunch(c Config, profile, project string, peer *Peer) (Session, error) {
	p, ok := c.Profiles[profile]
	if !ok {
		return Session{}, fmt.Errorf("profile %q is not configured", profile)
	}
	if !p.enabled() {
		return Session{}, fmt.Errorf("profile %q is disabled", profile)
	}
	if p.Shell != "" {
		return Session{}, fmt.Errorf("profile %s: SSH peers do not support shell profiles", profile)
	}
	env := agentEnv(os.Environ(), p.Env)
	command := peer.sshCommand(sshSessionName(profile, project), profile, project, p.Command)
	if _, err := resolveExecutable(command[0], env, ""); err != nil {
		return Session{}, fmt.Errorf("peer %s: %w", peer.Host, err)
	}
	return Session{Profile: profile, Project: project, Host: peer.Host, Direct: &directLaunch{Command: command, Env: env}}, nil
}

func (p Peer) baseLabel(profiles map[string]Profile) string {
	agent := "Codex"
	if p.ssh() {
		agent = profiles[p.profileID()].Label
	}
	label := "New " + agent + " [" + p.Host + "]"
	if p.Name != p.Host {
		label += " " + p.Name
	}
	return label
}

// menuLabel names the profile only when another peer would show the same label.
func (p Peer) menuLabel(c Config) string {
	label := p.baseLabel(c.Profiles)
	for _, other := range c.Peers {
		if other.profileID() != p.profileID() && other.baseLabel(c.Profiles) == label {
			return label + " [" + p.profileID() + "]"
		}
	}
	return label
}

type folderResult struct {
	Rows []string `json:"rows,omitempty"`
	Path string   `json:"path,omitempty"`
}

const folderRoute = "/v1/folders/"

// Both pickers resolve relative input on the machine that owns the directory.
func lookupFolder(home, operation, input string) (folderResult, error) {
	switch operation {
	case "suggest":
		return folderResult{Rows: directorySuggestions(home, input)}, nil
	case "resolve":
		if input != "" && !hasControl(input) {
			path, err := canonicalDir(homePath(home, input))
			return folderResult{Path: path}, err
		}
	}
	return folderResult{}, errors.New("directory unavailable")
}

func folderHandler(home, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		operation, ok := strings.CutPrefix(r.URL.Path, folderRoute)
		if !ok || (operation != "suggest" && operation != "resolve") {
			http.NotFound(w, r)
			return
		}
		result, err := lookupFolder(home, operation, r.URL.Query().Get("input"))
		if err != nil {
			http.Error(w, "directory unavailable", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	})
}

func serveFolders(ctx context.Context, s *FolderService) error {
	if s == nil {
		return fmt.Errorf("configure [folder_service] before starting the listener")
	}
	token := os.Getenv(s.TokenEnv)
	if token == "" {
		return fmt.Errorf("folder service authentication token %s is unset or empty", s.TokenEnv)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: net.JoinHostPort(s.Listen, strconv.Itoa(s.Port)), Handler: folderHandler(home, token),
		ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
	}
	stop := context.AfterFunc(ctx, func() { server.Close() })
	defer stop()
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return ctx.Err()
	}
	return err
}

// Direct connections keep peer bearer credentials on the configured network.
var folderClient = &http.Client{
	Transport: &http.Transport{}, Timeout: 4 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// An explicit file lets desktop launches read a peer credential on demand.
func peerToken(file, name, value string) (string, error) {
	if file != "" {
		if !filepath.IsAbs(file) && !strings.HasPrefix(file, "~/") {
			return "", fmt.Errorf("%s token file needs an absolute or home-relative path", name)
		}
		path, err := expandPath(file)
		if err != nil {
			return "", err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read %s token file: %w", name, err)
		}
		value = strings.TrimSpace(string(b))
	}
	if value == "" || hasControl(value) {
		return "", fmt.Errorf("authentication token %s is missing or invalid", name)
	}
	return value, nil
}

func (p Peer) folders(ctx context.Context, operation, input string) (folderResult, error) {
	var result folderResult
	token, err := peerToken(p.SearchTokenFile, p.SearchTokenEnv, os.Getenv(p.SearchTokenEnv))
	if err != nil {
		return result, err
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(p.Host, strconv.Itoa(p.SearchPort)), Path: folderRoute + operation,
		RawQuery: url.Values{"input": {input}}.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := folderClient.Do(req)
	if err != nil {
		return result, errors.New("folder service unreachable")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return result, errors.New("folder service authentication failed")
	case http.StatusNotFound:
		return result, errors.New("directory unavailable")
	default:
		return result, fmt.Errorf("folder service returned HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&result); err != nil {
		return folderResult{}, errors.New("invalid folder service response")
	}
	for _, row := range result.Rows {
		if row == "" || hasControl(row) {
			return folderResult{}, errors.New("invalid directory suggestion")
		}
	}
	if operation == "resolve" && (!filepath.IsAbs(result.Path) || filepath.Clean(result.Path) != result.Path || hasControl(result.Path)) {
		return folderResult{}, errors.New("invalid resolved directory")
	}
	return result, nil
}
