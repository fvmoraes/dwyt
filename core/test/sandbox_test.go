//go:build integration && (linux || darwin)

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type sandbox struct {
	t                                             *testing.T
	ctx                                           context.Context
	client                                        *http.Client
	root, dwytHome, apiURL, executable, installed string
	env                                           []string
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	t.Cleanup(cancel)
	s := &sandbox{t: t, ctx: ctx, root: root, dwytHome: filepath.Join(root, ".dwyt"),
		client:     &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		executable: filepath.Join(root, "dwyt")}
	s.installed = filepath.Join(s.dwytHome, "bin", "dwyt")
	for _, path := range []string{s.dwytHome, filepath.Join(root, "bin")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"xdg-open", "open"} {
		if err := os.WriteFile(filepath.Join(root, "bin", name), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Reserve loopback ports through the build. Only the test binary sees the
	// alternate defaults; no production env switch or user config is needed.
	ports := map[string]string{}
	for _, old := range []string{"2737", "9749", "8787"} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		ports[old] = fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	}
	s.apiURL = "http://127.0.0.1:" + ports["2737"] + "/api"
	s.env = []string{"HOME=" + root, "DWYT_HOME=" + s.dwytHome, "PATH=" + filepath.Join(root, "bin"),
		"DWYT_API_URL=" + s.apiURL, "DWYT_HEADROOM_PORT=" + ports["8787"], "TMPDIR=" + root,
		"CBM_CACHE_DIR=" + root + "/cache", "CBM_RUNTIME_DIR=" + root + "/runtime", "XDG_RUNTIME_DIR=" + root}
	core, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	replacements := map[string]string{}
	replacer := strings.NewReplacer("2737", ports["2737"], "9749", ports["9749"], "8787", ports["8787"])
	for _, dir := range []string{"cmd/dwyt/cli/root", "internal/env", "internal/mcp", "internal/server", "internal/status", "internal/mcpregistry", "internal/kiropow", "internal/install"} {
		files, err := filepath.Glob(filepath.Join(core, dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			src := readFile(t, file)
			if updated := replacer.Replace(src); updated != src {
				out := filepath.Join(root, fmt.Sprintf("overlay%d.go", len(replacements)))
				writeFile(t, out, updated)
				replacements[file] = out
			}
		}
	}
	b, err := json.Marshal(map[string]any{"Replace": replacements})
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(root, "overlay.json")
	writeFile(t, overlay, string(b))
	build := exec.CommandContext(ctx, "go", "build", "-overlay", overlay, "-o", s.executable, ".")
	build.Dir = core
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	return s
}

func (s *sandbox) project(name, file, data string) string {
	path := filepath.Join(s.root, name)
	if err := os.MkdirAll(filepath.Join(path, ".git"), 0700); err != nil {
		s.t.Fatal(err)
	}
	writeFile(s.t, filepath.Join(path, file), data)
	return path
}

func (s *sandbox) command(dir, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(s.ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(s.env, "DWYT_PROJECT="+dir)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (s *sandbox) run(dir, bin string, args ...string) {
	s.t.Helper()
	if out, err := s.command(dir, bin, args...).CombinedOutput(); err != nil {
		s.t.Fatalf("%v: %v: %s", args, err, out)
	}
}

func (s *sandbox) start(project string) func() {
	s.t.Helper()
	cmd := s.command(project, s.installed, "daemon")
	cmd.Dir = s.root
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	stop := sync.OnceFunc(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(12 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			s.t.Error("daemon shutdown timed out")
		}
		s.client.CloseIdleConnections()
	})
	s.t.Cleanup(stop)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			s.t.Fatal("daemon exited before readiness")
		case <-time.After(25 * time.Millisecond):
		}
		if resp, err := s.client.Get(s.apiURL + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var record struct {
					PID int `json:"pid"`
				}
				raw := readFile(s.t, filepath.Join(s.dwytHome, "run", "daemon.pid"))
				if json.Unmarshal([]byte(raw), &record) != nil || record.PID != cmd.Process.Pid {
					s.t.Fatal("unexpected daemon owner")
				}
				return stop
			}
		}
	}
	s.t.Fatal("daemon did not become ready")
	return stop
}
