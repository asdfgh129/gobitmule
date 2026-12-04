// Package main implements the repository-root build/run helper.
//
// It is a single Go program so the same commands work on Windows, macOS and
// Linux without shipping a pile of platform-specific .bat/.sh files:
//
//	go run . build            # web UI + dist/GoBitMule(.exe) + smoke check
//	go run . run              # stop the old daemon, then start a fresh one
//	go run . run --foreground # same, but keep the daemon attached to the shell
//	go run . stop             # only stop the current daemon
//	go run . status           # show the discovered daemon
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	modulePath    = "github.com/asdfgh129/gobitmule"
	defaultListen = "127.0.0.1:50196"
	discoveryFile = "daemon.json"
)

type discovery struct {
	Addr      string `json:"addr"`
	PID       int    `json:"pid"`
	Version   string `json:"version"`
	StartedAt int64  `json:"startedAt"`
}

type taskState struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "build":
		err = cmdBuild(os.Args[2:])
	case "run":
		err = cmdRun(os.Args[2:])
	case "stop":
		err = cmdStop(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "help", "-h", "--help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stdout, `GoBitMule local helper (cross-platform, Go only)

Usage:
  go run . build [--skip-web]
      Build web UI (when npm is available) and dist/GoBitMule(.exe), then smoke test it.

  go run . run [--build] [--config PATH] [--listen ADDR] [--log-level LEVEL]
               [--log-file PATH] [--open-browser] [--foreground]
      Gracefully stop the discovered daemon, preserve running task progress,
      then start a fresh daemon. Detached by default; --foreground keeps it attached.

  go run . stop
      Gracefully stop the discovered daemon without starting a new one.

  go run . status
      Print the discovered daemon address, PID and health.

Notes:
  - Discovery file: <user config dir>/ud/daemon.json (same as the daemon).
  - Set UD_REMOTE_TOKEN when the daemon requires a bearer token.
  - Build always uses CGO_ENABLED=0 and -buildvcs=false, independent of GOFLAGS.
`)
}

// ---------- build ----------

func cmdBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	skipWeb := fs.Bool("skip-web", false, "reuse the embedded UI instead of rebuilding web/")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	env := childEnv()

	bin := binaryPath(root)
	if binaryInUse(bin) {
		fmt.Println("target binary is in use by the daemon; stopping it before rebuild")
		if err := stopDaemon(); err != nil {
			return fmt.Errorf("stop daemon before build: %w", err)
		}
	}

	if !*skipWeb {
		if npm, ok := lookPath("npm"); ok {
			fmt.Println("[1/3] Build embedded Web UI")
			if err := runCmd(npm, []string{"run", "build", "--prefix", "web"}, root, env); err != nil {
				return fmt.Errorf("web build: %w", err)
			}
		} else {
			fmt.Println("[1/3] npm not found; keeping the committed embedded UI")
		}
	} else {
		fmt.Println("[1/3] Skip web UI (--skip-web)")
	}

	version := gitOutput(root, "describe", "--tags", "--always", "--dirty")
	if version == "" {
		version = "dev"
	}
	commit := gitOutput(root, "rev-parse", "--short", "HEAD")
	if commit == "" {
		commit = "unknown"
	}
	buildID := time.Now().UTC().Format("20060102T150405Z")
	ldflags := fmt.Sprintf(
		"-s -w -X %s/internal/version.Version=%s -X %s/internal/version.BuildID=%s -X %s/internal/version.Commit=%s",
		modulePath, version, modulePath, buildID, modulePath, commit)

	fmt.Println("[2/3] Build", bin)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return err
	}
	if err := runCmd("go", []string{
		"build", "-trimpath", "-buildvcs=false", "-ldflags", ldflags,
		"-o", bin, "./cmd/gobitmule",
	}, root, env); err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	fmt.Println("[3/3] Smoke check")
	if err := runCmd(bin, []string{"version"}, root, env); err != nil {
		return fmt.Errorf("version smoke check: %w", err)
	}
	fmt.Println("BUILD_OK")
	return nil
}

// ---------- run / stop / status ----------

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	doBuild := fs.Bool("build", false, "build before starting")
	config := fs.String("config", "config.yaml", "config path (relative to the repository root)")
	listen := fs.String("listen", defaultListen, "daemon listen address")
	level := fs.String("log-level", "debug", "debug|info|warn|error")
	logFile := fs.String("log-file", filepath.Join("dist", "GoBitMule.log"), "daemon log file")
	openBrowser := fs.Bool("open-browser", false, "open the Web console at startup")
	foreground := fs.Bool("foreground", false, "keep the daemon attached to this shell")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := repoRoot()
	if err != nil {
		return err
	}
	bin := binaryPath(root)
	if *doBuild || !fileExists(bin) {
		if err := cmdBuild(nil); err != nil {
			return err
		}
	}

	old, _, _ := readDiscovery()
	if err := stopDaemon(); err != nil {
		return err
	}
	return startDaemon(root, bin, *config, *listen, *level, *logFile, *openBrowser, *foreground, old)
}

func cmdStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	return stopDaemon()
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	d, path, err := readDiscovery()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Println("no daemon discovered")
			return nil
		}
		return err
	}
	healthy := healthOK(d.Addr, 2*time.Second)
	b, _ := json.MarshalIndent(map[string]any{
		"discovery": path, "addr": d.Addr, "pid": d.PID,
		"version": d.Version, "startedAt": d.StartedAt, "healthy": healthy,
	}, "", "  ")
	fmt.Println(string(b))
	return nil
}

func stopDaemon() error {
	d, path, err := readDiscovery()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Println("no running daemon discovered")
			return nil
		}
		return err
	}
	if d.PID <= 0 {
		_ = os.Remove(path)
		return nil
	}
	fmt.Printf("old daemon: pid=%d addr=%s\n", d.PID, d.Addr)

	if healthOK(d.Addr, 2*time.Second) {
		if n := pauseRunningTasks(d.Addr); n > 0 {
			fmt.Printf("paused %d running task(s) before shutdown\n", n)
		}
		code, _, postErr := httpDo(context.Background(), http.MethodPost,
			"http://"+d.Addr+"/api/v1/shutdown", "")
		switch {
		case postErr == nil && (code == http.StatusOK || code == http.StatusAccepted):
			fmt.Println("requested graceful shutdown")
		case postErr != nil:
			fmt.Println("shutdown request failed:", postErr, "(falling back to process signal)")
		default:
			fmt.Printf("daemon has no shutdown endpoint (HTTP %d); falling back to process signal\n", code)
		}
		if waitExit(d.PID, d.Addr, 20*time.Second) {
			fmt.Println("old daemon exited gracefully")
		}
	}

	if processAlive(d.PID) {
		fmt.Println("old daemon still alive; terminating process", d.PID)
		if err := terminateProcess(d.PID); err != nil {
			return err
		}
	}
	_ = os.Remove(path)
	if !waitHealthDown(d.Addr, 10*time.Second) {
		return fmt.Errorf("port %s is still serving after shutdown", d.Addr)
	}
	fmt.Println("old daemon stopped; port released")
	return nil
}

func startDaemon(root, bin, config, listen, level, logFile string, openBrowser, foreground bool, old *discovery) error {
	args := []string{
		"--config", config,
		"--listen", listen,
		"--open-browser=" + strconv.FormatBool(openBrowser),
		"--log-level", level,
	}
	logPath := logFile
	if !filepath.IsAbs(logPath) {
		logPath = filepath.Join(root, logPath)
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = root
	cmd.Env = childEnv()
	cmd.Stdin = nil
	cmd.Stdout = out
	cmd.Stderr = out
	setDetached(cmd)
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		return err
	}
	_ = out.Close() // the child owns its descriptor now
	fmt.Printf("new daemon started: pid=%d log=%s\n", cmd.Process.Pid, logPath)

	if foreground {
		return cmd.Wait()
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		d, _, err := readDiscovery()
		if err == nil && d.PID == cmd.Process.Pid && healthOK(d.Addr, time.Second) {
			if old == nil || d.StartedAt != old.StartedAt || d.PID != old.PID {
				b, _ := json.Marshal(map[string]any{"addr": d.Addr, "pid": d.PID, "version": d.Version})
				fmt.Println("daemon ready:", string(b))
				return nil
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("new daemon did not become healthy within 20s; check " + logPath)
}

// ---------- discovery / HTTP ----------

func discoveryPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ud", discoveryFile), nil
}

func readDiscovery() (*discovery, string, error) {
	path, err := discoveryPath()
	if err != nil {
		return nil, "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, path, err
	}
	var d discovery
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, path, fmt.Errorf("invalid discovery file %s: %w", path, err)
	}
	return &d, path, nil
}

func pauseRunningTasks(addr string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code, body, err := httpDo(ctx, http.MethodGet, "http://"+addr+"/api/v1/tasks", "")
	if err != nil || code != http.StatusOK {
		return 0
	}
	var listed struct {
		Tasks []taskState `json:"tasks"`
	}
	if err := json.Unmarshal(body, &listed); err != nil {
		return 0
	}
	paused := 0
	for _, t := range listed.Tasks {
		if !strings.EqualFold(t.State, "Running") {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		code, _, err := httpDo(ctx, http.MethodPost,
			"http://"+addr+"/api/v1/tasks/"+t.ID+"/pause", "")
		cancel()
		if err == nil && code == http.StatusOK {
			paused++
		}
	}
	return paused
}

func httpDo(ctx context.Context, method, url, payload string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token := os.Getenv("UD_REMOTE_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

func healthOK(addr string, timeout time.Duration) bool {
	if addr == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	code, _, err := httpDo(ctx, http.MethodGet, "http://"+addr+"/api/v1/healthz", "")
	return err == nil && code == http.StatusOK
}

func waitHealthDown(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !healthOK(addr, 700*time.Millisecond) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// ---------- process helpers ----------

func waitExit(pid int, addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) && !healthOK(addr, 700*time.Millisecond) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/NH").Output()
		if err != nil {
			return false
		}
		for _, f := range strings.Fields(strings.ReplaceAll(string(out), ",", " ")) {
			if f == strconv.Itoa(pid) {
				return true
			}
		}
		return false
	}
	return exec.Command("kill", "-0", strconv.Itoa(pid)).Run() == nil
}

func terminateProcess(pid int) error {
	pidStr := strconv.Itoa(pid)
	if runtime.GOOS == "windows" {
		_ = exec.Command("taskkill", "/PID", pidStr).Run()
		if waitProcessGone(pid, 4*time.Second) {
			return nil
		}
		if err := exec.Command("taskkill", "/PID", pidStr, "/F").Run(); err != nil {
			return fmt.Errorf("taskkill /F %s: %w", pidStr, err)
		}
	} else {
		_ = exec.Command("kill", "-TERM", pidStr).Run()
		if waitProcessGone(pid, 4*time.Second) {
			return nil
		}
		if err := exec.Command("kill", "-KILL", pidStr).Run(); err != nil {
			return fmt.Errorf("kill -KILL %s: %w", pidStr, err)
		}
	}
	if !waitProcessGone(pid, 6*time.Second) {
		return fmt.Errorf("process %s did not terminate", pidStr)
	}
	return nil
}

func waitProcessGone(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// ---------- generic helpers ----------

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("go.mod not found: run this helper inside the repository")
}

func binaryPath(root string) string {
	name := "GoBitMule"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(root, "dist", name)
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// binaryInUse reports whether the local target executable is currently held
// by the discovered daemon. Windows cannot replace a running .exe, so build
// must stop that process first; on Unix in-place replacement is fine.
func binaryInUse(path string) bool {
	if !fileExists(path) {
		return false
	}
	if runtime.GOOS == "windows" {
		d, _, err := readDiscovery()
		return err == nil && d.PID > 0 && processAlive(d.PID)
	}
	return false
}

func childEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GOFLAGS=") || strings.HasPrefix(kv, "CGO_ENABLED=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "CGO_ENABLED=0")
}

func lookPath(name string) (string, bool) {
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath(name + ".cmd"); err == nil {
			return p, true
		}
	}
	return "", false
}

func gitOutput(root string, args ...string) string {
	if _, ok := lookPath("git"); !ok {
		return ""
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = childEnv()
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func runCmd(name string, args []string, dir string, env []string) error {
	fmt.Println("+", name, strings.Join(args, " "))
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
