package launcher

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRofiRemoteModeAcceptsEditsDuringLookup(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	flags, err := exec.Command("pkg-config", "--cflags", "--libs", "rofi", "gio-2.0").Output()
	if err != nil {
		t.Skip("Rofi mode development files unavailable")
	}
	dir := t.TempDir()
	driver := filepath.Join(dir, "driver")
	args := []string{"-std=c11", "-Wall", "-Wextra", "-Werror", "../../rofi/remote-path.c", "../../rofi/tests/remote-path.c", "-o", driver}
	if out, err := exec.Command(cc, append(args, strings.Fields(string(flags))...)...).CombinedOutput(); err != nil {
		t.Fatalf("compile mode: %v: %s", err, out)
	}
	canceled := make(chan struct{})
	peer, _ := testPeer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		input := r.URL.Query().Get("input")
		switch {
		case input == "old":
			if err := os.WriteFile(filepath.Join(dir, "old-request-started"), nil, 0600); err != nil {
				t.Error(err)
			}
			<-r.Context().Done()
			close(canceled)
		case r.URL.Path == folderRoute+"suggest" && input == "new":
			json.NewEncoder(w).Encode(folderResult{Rows: []string{"new folder "}})
		case r.URL.Path == folderRoute+"resolve" && input == "new folder ":
			json.NewEncoder(w).Encode(folderResult{Path: "/remote/new folder "})
		default:
			http.NotFound(w, r)
		}
	}))
	data, err := json.Marshal(peer)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(testLauncher, filepath.Join(dir, "launcher")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), driver)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mode: %v: %s", err, out)
	}
	if path, err := os.Readlink(filepath.Join(dir, "selection")); err != nil || path != "/remote/new folder " {
		t.Fatalf("wrong selected path %q: %v", path, err)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("superseded lookup stayed open")
	}
}
