// Package ctlcmd owns the CLI control-plane client (docs/07 §3). It is
// importable so the unified GoBitMule binary can expose the same commands.
package ctlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/asdfgh129/gobitmule/internal/app"
	"github.com/asdfgh129/gobitmule/internal/version"
)

// ProgramName is used in help/version/error output by the calling binary.
var ProgramName = "udctl"

var (
	addrFlag        string
	tokenFlag       string
	configPath      string
	rawJSON         bool
	insecurePlugins bool
	openBrowser     bool
)

type cli struct {
	base  string
	token string
	http  *http.Client
}

func Run(argv []string) {
	fs := flag.NewFlagSet(ProgramName, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&addrFlag, "addr", "", "daemon address (default: UD_ADDR or local discovery file)")
	fs.StringVar(&tokenFlag, "token", "", "bearer token (default: UD_TOKEN)")
	fs.StringVar(&configPath, "config", "", "config.yaml (only for `"+ProgramName+" daemon`)")
	fs.BoolVar(&rawJSON, "json", false, "print raw JSON without indentation")
	fs.BoolVar(&insecurePlugins, "insecure-plugins", false,
		"skip plugin rule-pack signature verification (local development only)")
	fs.BoolVar(&openBrowser, "open-browser", false,
		"open the Web console in the default browser (daemon command only)")
	if err := fs.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	args := fs.Args()
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Println(ProgramName, version.String())
		return
	}
	if args[0] == "daemon" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := app.Run(ctx, app.Options{
			ConfigPath: configPath, Listen: addrFlag, InsecurePlugins: insecurePlugins,
			OpenBrowser: openBrowser,
		}); err != nil {
			fatal(err)
		}
		return
	}
	// Plugin tooling is entirely offline: it must work without a running daemon.
	if args[0] == "plugin" {
		if err := pluginCommand(args[1:]); err != nil {
			fatal(err)
		}
		return
	}
	// Release/ops commands work on the local data directory and must run
	// WITHOUT the daemon (docs/13 §8.5: 停 daemon → 恢复备份 DB). They are
	// dispatched before newCLI, which exits when no daemon is discoverable.
	if args[0] == "backup" || args[0] == "restore" || args[0] == "migrate" {
		if err := opsCommand(args[0], args[1:]); err != nil {
			fatal(err)
		}
		return
	}

	c := newCLI()
	var err error
	switch args[0] {
	case "add":
		err = c.add(args[1:])
	case "list":
		err = c.list(args[1:])
	case "show":
		err = c.show(args[1:])
	case "pause", "resume", "cancel":
		err = c.action(args[0], args[1:])
	case "rm":
		err = c.remove(args[1:])
	case "resolve":
		err = c.resolve(args[1:])
	case "capabilities", "stats", "health":
		err = c.simple("GET", "/api/v1/"+map[string]string{"capabilities": "capabilities", "stats": "stats", "health": "healthz"}[args[0]], nil)
	case "config":
		err = c.config(args[1:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fatal(err)
	}
}

func newCLI() *cli {
	base := addrFlag
	if base == "" {
		base = os.Getenv("UD_ADDR")
	}
	if base == "" {
		if d, err := app.ReadDiscovery(); err == nil && d.Addr != "" {
			base = d.Addr
		}
	}
	if base == "" {
		fmt.Fprintln(os.Stderr, "找不到 daemon：请用 --addr 指定、设置 UD_ADDR，或先启动 udd（本地发现文件）")
		os.Exit(2)
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "http://" + base
	}
	token := tokenFlag
	if token == "" {
		token = os.Getenv("UD_TOKEN")
	}
	return &cli{base: strings.TrimSuffix(base, "/"), token: token,
		http: &http.Client{Timeout: 30 * time.Second}}
}

func (c *cli) do(method, path string, body any) ([]byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("daemon 连接失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &envelope) == nil && envelope.Error.Code != "" {
			return nil, fmt.Errorf("%s: %s", envelope.Error.Code, envelope.Error.Message)
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, nil
}

func output(data []byte) error {
	if rawJSON {
		_, err := os.Stdout.Write(data)
		return err
	}
	var v any
	if json.Unmarshal(data, &v) != nil {
		_, err := os.Stdout.Write(data)
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

func (c *cli) add(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	var dir, limit, out, post string
	var conn int
	var force bool
	fs.StringVar(&dir, "dir", "", "output directory")
	fs.StringVar(&limit, "limit", "", "per-task rate, e.g. 2MiB/s")
	fs.StringVar(&out, "out", "", "output filename")
	fs.StringVar(&post, "post-process", "none", "postprocessor name")
	fs.IntVar(&conn, "conn", 0, "max connections")
	fs.BoolVar(&force, "force", false, "allow a parallel task for an already-known download source")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: %s add <input> [--dir] [--limit] [--conn] [--out] [--post-process] [--force]", ProgramName)
	}
	body := map[string]any{
		"input": fs.Arg(0), "force": force,
		"options": map[string]any{
			"dir": dir, "maxDownloadLimit": limit, "maxConnections": conn,
			"out": out, "postProcess": post,
		},
	}
	data, err := c.do("POST", "/api/v1/tasks", body)
	if err != nil {
		return err
	}
	var created struct {
		ID         string `json:"id"`
		Idempotent bool   `json:"idempotent"`
	}
	_ = json.Unmarshal(data, &created)
	if created.ID != "" && !rawJSON {
		if created.Idempotent {
			fmt.Println("任务已存在:", created.ID)
		} else {
			fmt.Println("任务已创建:", created.ID)
		}
	}
	return output(data)
}

func (c *cli) list(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	var state string
	fs.StringVar(&state, "state", "", "filter by state")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	data, err := c.do("GET", "/api/v1/tasks?state="+state, nil)
	if err != nil {
		return err
	}
	return output(data)
}

func (c *cli) show(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("用法: %s show <id>", ProgramName)
	}
	data, err := c.do("GET", "/api/v1/tasks/"+args[0], nil)
	if err != nil {
		return err
	}
	return output(data)
}

func (c *cli) action(name string, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("用法: %s %s <id>", ProgramName, name)
	}
	data, err := c.do("POST", "/api/v1/tasks/"+args[0]+"/"+name, nil)
	if err != nil {
		return err
	}
	return output(data)
}

func (c *cli) remove(args []string) error {
	fs := flag.NewFlagSet("rm", flag.ContinueOnError)
	withFiles := fs.Bool("with-files", false, "also delete downloaded files")
	if err := fs.Parse(reorderFlags(args)); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("用法: %s rm <id> [--with-files]", ProgramName)
	}
	path := "/api/v1/tasks/" + fs.Arg(0)
	if *withFiles {
		path += "?withFiles=true"
	}
	data, err := c.do("DELETE", path, nil)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		fmt.Println("已删除")
		return nil
	}
	return output(data)
}

func (c *cli) resolve(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("用法: %s resolve <input>", ProgramName)
	}
	data, err := c.do("POST", "/api/v1/resolve", map[string]any{"input": args[0]})
	if err != nil {
		return err
	}
	return output(data)
}

func (c *cli) simple(method, path string, body any) error {
	data, err := c.do(method, path, body)
	if err != nil {
		return err
	}
	return output(data)
}

func (c *cli) config(args []string) error {
	if len(args) == 0 || args[0] == "get" {
		data, err := c.do("GET", "/api/v1/config", nil)
		if err != nil {
			return err
		}
		if len(args) == 2 {
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			return output(mustJSON(m[args[1]]))
		}
		return output(data)
	}
	if args[0] == "set" && len(args) == 3 {
		data, err := c.do("PATCH", "/api/v1/config", map[string]any{args[1]: args[2]})
		if err != nil {
			return err
		}
		return output(data)
	}
	return fmt.Errorf("用法: %s config get [key] | %s config set <key> <value>", ProgramName, ProgramName)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// reorderFlags lets users put options after the positional argument
// (`udctl add <url> --conn 4`), which Go's flag package does not support.
func reorderFlags(args []string) []string {
	boolFlags := map[string]bool{
		"--with-files": true, "-with-files": true,
		"--insecure-plugins": true, "-insecure-plugins": true,
	}
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && !boolFlags[a] && i+1 < len(args) &&
				!strings.HasPrefix(args[i+1], "-") {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

func usage() {
	fmt.Fprintf(os.Stderr, `%s — GoBitMule CLI (P0 / L0)

用法:
  %s [--addr host:port] [--token T] <command>

  add <input> [--dir] [--limit] [--conn] [--out] [--post-process] [--force]
  list [--state]            show <id> | pause <id> | resume <id> | cancel <id>
  rm <id> [--with-files]    resolve <input>
  capabilities | stats | health
  config get [key] | config set <flat.key> <value>
  daemon [--config <file>] [--listen 127.0.0.1:0] [--insecure-plugins] [--open-browser]
  backup <dir> [--db <路径>] [--config <文件>]
  restore <dir> [--db <路径>]        （须先停止 daemon）
  migrate [--from N] [--db <路径>]   （须先停止 daemon）
  plugin scaffold <dir> | keygen | sign <dir> --key <file>
  plugin verify <dir> [--key <file>] [--insecure-plugins]
  plugin test <dir> --fixture <file> [--key <file>] [--insecure-plugins]
  plugin list <dir> [--key <file>] [--insecure-plugins]
  version

backup / restore / migrate 为离线运维命令（docs/13 §8/§11）：作用于本地数据目录、
须先停止 daemon；数据库路径优先级 --db > UD_DB > 用户配置目录 ud/state.db。
daemon 地址优先级: --addr > UD_ADDR > 本地发现文件（不占用固定 6800 端口）。`, ProgramName, ProgramName)
	fmt.Fprintln(os.Stderr)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, ProgramName+":", err)
	os.Exit(1)
}
