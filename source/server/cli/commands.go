package cli

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"kamiyadown/bilibili"
	"kamiyadown/common"
	"kamiyadown/service"
	"kamiyadown/task"
	"kamiyadown/util"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mattn/go-isatty"
)

type Env struct {
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	IsTTYIn    bool
	IsTTYErr   bool
	NoColorEnv bool
	Now        func() time.Time
}

func DefaultEnv() Env {
	inTTY := isatty.IsTerminal(os.Stdin.Fd()) || isatty.IsCygwinTerminal(os.Stdin.Fd())
	errTTY := isatty.IsTerminal(os.Stderr.Fd()) || isatty.IsCygwinTerminal(os.Stderr.Fd())
	return Env{
		Stdin:      os.Stdin,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		IsTTYIn:    inTTY,
		IsTTYErr:   errTTY,
		NoColorEnv: strings.TrimSpace(os.Getenv("NO_COLOR")) != "",
		Now:        time.Now,
	}
}

type GlobalFlags struct {
	Server         string
	DataDir        string
	Timeout        time.Duration
	NonInteractive bool
	NoAutostart    bool
	Public         bool
	Yes            bool
	NoColor        bool
	InvertQR       bool
	Pretty         bool
	RemovedLANFlag bool
}

type Runner struct {
	env       Env
	global    GlobalFlags
	client    *Client
	inSession bool
}

func (r *Runner) isInteractive() bool {
	return !r.global.NonInteractive && r.env.IsTTYIn && r.env.IsTTYErr
}

const removedLANMsg = "局域网托管、认领与跨设备传输功能已在 v2.4.0 完整移除，kamiyadown 现为纯本机 GUI+CLI 下载工具"

func featureRemovedEnvelope(cmd string) Envelope {
	return NewErrorEnvelope(cmd, ExitUsage, "FEATURE_REMOVED", removedLANMsg, "请直接使用本机模式（默认 local）", nil)
}

func Run(args []string, env Env) int {
	if env.Now == nil {
		env.Now = time.Now
	}
	gf, rest, showHelp, showVersion, err := parseGlobalFlags(args)
	if err != nil {
		_ = WriteEnvelope(env.Stdout, NewErrorEnvelope("kdown", ExitUsage, "INVALID_ARGS", err.Error(), "运行 kdown --help 查看用法", nil), gf.Pretty)
		return ExitUsage
	}
	if gf.RemovedLANFlag {
		e := featureRemovedEnvelope("kdown")
		_ = WriteEnvelope(env.Stdout, e, gf.Pretty)
		return e.ExitCode
	}
	if showVersion {
		_ = WriteEnvelope(env.Stdout, NewOKEnvelope("version", map[string]any{
			"name":           "kdown",
			"version":        CLIVersion,
			"schema_version": SchemaVersion,
			"author":         common.Author,
		}), gf.Pretty)
		return ExitOK
	}
	if showHelp || (len(rest) == 1 && (rest[0] == "help" || rest[0] == "-h" || rest[0] == "--help")) {
		writeHelp(env.Stdout)
		return ExitOK
	}
	if len(rest) == 0 {
		if !gf.NonInteractive && env.IsTTYIn && env.IsTTYErr {
			rest = []string{"interactive"}
		} else {
			writeHelp(env.Stderr)
			_ = WriteEnvelope(env.Stdout, NewErrorEnvelope("kdown", ExitUsage, "COMMAND_REQUIRED", "非交互模式下必须指定子命令", "运行 kdown --help 查看所有子命令，或在交互终端直接运行 kdown", nil), gf.Pretty)
			return ExitUsage
		}
	}
	if rest[0] == "lan" {
		e := featureRemovedEnvelope("lan")
		_ = WriteEnvelope(env.Stdout, e, gf.Pretty)
		return e.ExitCode
	}
	if hasRemovedDeliveryFlag(rest) {
		e := featureRemovedEnvelope(rest[0])
		_ = WriteEnvelope(env.Stdout, e, gf.Pretty)
		return e.ExitCode
	}

	if rest[0] == "version" && len(rest) == 1 {
		_ = WriteEnvelope(env.Stdout, NewOKEnvelope("version", map[string]any{
			"name":           "kdown",
			"version":        CLIVersion,
			"schema_version": SchemaVersion,
			"author":         common.Author,
		}), gf.Pretty)
		return ExitOK
	}

	explicitServer := gf.Server != "" || strings.TrimSpace(os.Getenv("KAMIYADOWN_SERVER")) != ""
	serverURL := gf.Server
	if serverURL == "" {
		serverURL = ResolveDefaultServerURL(gf.DataDir)
	}
	client, err := NewClient(serverURL, gf.Timeout)
	if err != nil {
		_ = WriteEnvelope(env.Stdout, NewErrorEnvelope(rest[0], ExitUsage, "INVALID_SERVER", err.Error(), "", nil), gf.Pretty)
		return ExitUsage
	}
	client.ExpectedDataDirID = ResolveExpectedDataDirID(explicitServer, gf.DataDir)

	r := &Runner{env: env, global: gf, client: client}

	baseCtx := context.Background()
	ctx, stop := signal.NotifyContext(baseCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	isLongLived := rest[0] == "session" || rest[0] == "interactive"
	if gf.Timeout > 0 && !isLongLived {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, gf.Timeout)
		defer cancel()
	}

	// Auto-start a managed loopback backend only in default local mode (no explicit --server).
	// Strict identity verification runs on every API call inside Client.DoJSON / DownloadToFile.
	skipBootstrap := explicitServer || rest[0] == "version" || rest[0] == "help" ||
		(rest[0] == "server" && len(rest) > 1 && (rest[1] == "status" || rest[1] == "stop" || rest[1] == "quit"))
	if !skipBootstrap && !gf.NoAutostart {
		if _, berr := EnsureBackend(ctx, serverURL, gf.DataDir, gf.NoAutostart); berr != nil {
			var incompatErr *IncompatibleBackendError
			if errors.As(berr, &incompatErr) {
				e := mapErr(rest[0], berr)
				_ = WriteEnvelope(env.Stdout, e, gf.Pretty)
				return e.ExitCode
			}
			// Do not fail pure session startup if backend is explicitly down; individual calls report accurately.
			if rest[0] != "session" {
				e := mapErr(rest[0], &BackendUnreachableError{Err: berr})
				_ = WriteEnvelope(env.Stdout, e, gf.Pretty)
				return e.ExitCode
			}
		}
	}

	envOut := r.dispatch(ctx, rest)
	if envOut.Command != "session" || !envOut.OK {
		_ = WriteEnvelope(env.Stdout, envOut, gf.Pretty)
	}
	return envOut.ExitCode
}

func parseGlobalFlags(args []string) (GlobalFlags, []string, bool, bool, error) {
	gf := GlobalFlags{Timeout: 60 * time.Second}
	var rest []string
	var showHelp, showVersion bool
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		switch {
		case a == "-h" || a == "--help":
			showHelp = true
		case a == "-v" || a == "--version":
			showVersion = true
		case a == "--non-interactive":
			gf.NonInteractive = true
		case a == "--no-autostart":
			gf.NoAutostart = true
		case a == "--public":
			gf.Public = true
		case a == "--yes" || a == "-y":
			gf.Yes = true
		case a == "--no-color":
			gf.NoColor = true
		case a == "--invert-qr":
			gf.InvertQR = true
		case a == "--pretty":
			gf.Pretty = true
		case a == "--lan-server" && i+1 < len(args):
			i++
			gf.RemovedLANFlag = true
		case a == "--lan-server" || strings.HasPrefix(a, "--lan-server="):
			gf.RemovedLANFlag = true
		case a == "--server" && i+1 < len(args):
			i++
			gf.Server = args[i]
		case strings.HasPrefix(a, "--server="):
			gf.Server = strings.TrimPrefix(a, "--server=")
		case a == "--data-dir" && i+1 < len(args):
			i++
			gf.DataDir = args[i]
		case strings.HasPrefix(a, "--data-dir="):
			gf.DataDir = strings.TrimPrefix(a, "--data-dir=")
		case a == "--timeout" && i+1 < len(args):
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil {
				return gf, nil, false, false, fmt.Errorf("无效的 --timeout 值：%s", args[i])
			}
			gf.Timeout = d
		case strings.HasPrefix(a, "--timeout="):
			raw := strings.TrimPrefix(a, "--timeout=")
			d, err := time.ParseDuration(raw)
			if err != nil {
				return gf, nil, false, false, fmt.Errorf("无效的 --timeout 值：%s", raw)
			}
			gf.Timeout = d
		default:
			rest = append(rest, args[i:]...)
			i = len(args)
			continue
		}
		i++
	}
	return gf, rest, showHelp, showVersion, nil
}

func hasRemovedDeliveryFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == "--delivery" && i+1 < len(args) {
			v := strings.ToLower(strings.TrimSpace(args[i+1]))
			if v == "staged" || v == "direct" || v == "lan" {
				return true
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "--delivery=") {
			v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(a, "--delivery=")))
			if v == "staged" || v == "direct" || v == "lan" {
				return true
			}
		}
	}
	return false
}

func mapErr(command string, err error) Envelope {
	if err == nil {
		return NewOKEnvelope(command, nil)
	}
	var authErr *AuthRequiredError
	if errors.As(err, &authErr) {
		return NewErrorEnvelope(command, ExitAuthOrConfirm, "AUTH_REQUIRED", authErr.Error(), "运行 kdown auth login 或在 GUI 中登录", nil)
	}
	var existsErr *FileExistsError
	if errors.As(err, &existsErr) {
		return NewErrorEnvelope(command, ExitError, "FILE_EXISTS", existsErr.Error(), "目标文件已存在并已保留；如需覆盖请显式传入 --overwrite", nil)
	}
	if errors.Is(err, util.ErrAtomicNoOverwriteUnsupported) {
		return NewErrorEnvelope(command, ExitError, "ATOMIC_COMMIT_UNSUPPORTED", err.Error(), "当前文件系统不支持原子无覆盖提交，已保留目标路径未改动", nil)
	}
	if errors.Is(err, util.ErrUnsafeDestination) {
		return NewErrorEnvelope(command, ExitError, "UNSAFE_DESTINATION", err.Error(), "请指定常规文件路径，不要指向目录、符号链接/重解析点或系统保留设备", nil)
	}
	var incompatErr *IncompatibleBackendError
	if errors.As(err, &incompatErr) {
		return NewErrorEnvelope(command, ExitBackendOrEnv, "INCOMPATIBLE_BACKEND", incompatErr.Error(), "确认端口上运行的是相同版本且匹配数据目录的 kamiyadown 本机服务", nil)
	}
	var unreachErr *BackendUnreachableError
	if errors.As(err, &unreachErr) {
		return NewErrorEnvelope(command, ExitBackendOrEnv, "BACKEND_UNREACHABLE", unreachErr.Error(), "确认 kamiyadown 主程序已安装并与 kdown 位于同一产品目录，或使用 --server 指定地址", nil)
	}
	if errors.Is(err, context.Canceled) {
		return NewErrorEnvelope(command, ExitCanceledOrTimeout, "CANCELED", "操作已取消", "", nil)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return NewErrorEnvelope(command, ExitCanceledOrTimeout, "TIMEOUT", "操作超时", "可增大 --timeout 后重试", nil)
	}
	return NewErrorEnvelope(command, ExitError, "OPERATION_FAILED", err.Error(), "", nil)
}

func newErrorWithData(command string, exitCode int, code, message, hint string, data any) Envelope {
	if exitCode == ExitOK {
		exitCode = ExitError
	}
	return Envelope{
		SchemaVersion: SchemaVersion,
		Command:       command,
		ExitCode:      exitCode,
		OK:            false,
		Data:          data,
		Error: &CLIError{
			Code:    code,
			Message: RedactSecrets(message),
			Hint:    RedactSecrets(hint),
		},
	}
}

func (r *Runner) dispatch(ctx context.Context, args []string) Envelope {
	if len(args) == 0 {
		return NewErrorEnvelope("kdown", ExitUsage, "COMMAND_REQUIRED", "请指定子命令", "运行 kdown --help 查看用法", nil)
	}
	cmd := args[0]
	rest := args[1:]
	switch cmd {
	case "help", "-h", "--help":
		if r.inSession {
			return NewOKEnvelope("help", buildStructuredHelp())
		}
		writeHelp(r.env.Stdout)
		return NewOKEnvelope("help", map[string]any{"shown": true})
	case "version":
		return NewOKEnvelope("version", map[string]any{"name": "kdown", "version": CLIVersion, "schema_version": SchemaVersion, "author": common.Author})
	case "health":
		return r.cmdHealth(ctx)
	case "server":
		return r.cmdServer(ctx, rest)
	case "auth":
		return r.cmdAuth(ctx, rest)
	case "login":
		return r.cmdAuth(ctx, append([]string{"login"}, rest...))
	case "logout":
		return r.cmdAuth(ctx, append([]string{"logout"}, rest...))
	case "parse":
		return r.cmdParse(ctx, rest)
	case "popular":
		return r.cmdPopular(ctx)
	case "inspect":
		return r.cmdInspect(ctx, rest)
	case "plan":
		return r.cmdDownload(ctx, rest, true)
	case "download":
		return r.cmdDownload(ctx, rest, false)
	case "queue":
		return r.cmdQueue(ctx, rest)
	case "config":
		return r.cmdConfig(ctx, rest)
	case "startup":
		return r.cmdStartup(ctx, rest)
	case "lan":
		return featureRemovedEnvelope("lan")
	case "session":
		if r.inSession {
			return NewErrorEnvelope("session", ExitUsage, "NESTED_SESSION_FORBIDDEN", "当前已在 JSONL 会话中，禁止嵌套启动 session", "请直接发送具体子命令或 exit", nil)
		}
		return r.cmdSession(ctx)
	case "interactive":
		if r.inSession {
			return NewErrorEnvelope("interactive", ExitUsage, "NESTED_SESSION_FORBIDDEN", "JSONL 会话中禁止启动交互菜单 interactive", "请直接发送具体子命令或 exit", nil)
		}
		return r.cmdInteractive(ctx)
	default:
		return NewErrorEnvelope(cmd, ExitUsage, "UNKNOWN_COMMAND", fmt.Sprintf("未知命令：%s", cmd), "运行 kdown --help 查看可用命令", nil)
	}
}

func buildStructuredHelp() map[string]any {
	return map[string]any{
		"name":           "kdown",
		"version":        CLIVersion,
		"schema_version": SchemaVersion,
		"commands": []string{
			"help", "version", "health", "server status", "server start", "server stop", "server quit",
			"auth status", "auth login", "auth logout",
			"parse", "popular", "inspect", "plan", "download",
			"queue list", "queue active", "queue show", "queue watch",
			"queue prioritize", "queue hold", "queue resume", "queue cancel",
			"queue retry", "queue delete", "queue save", "queue danmaku", "queue reveal", "queue export-csv",
			"config get", "config set", "startup status", "startup enable", "startup disable",
			"exit", "quit",
		},
		"exit_codes": map[string]string{
			"0": "成功",
			"1": "操作失败、部分失败、目标文件已存在或请求的媒体轨不可用",
			"2": "参数错误、已移除功能（FEATURE_REMOVED）或 JSON 输入错误（含嵌套 session/interactive）",
			"3": "未登录（AUTH_REQUIRED）或需要 --yes 确认（CONFIRMATION_REQUIRED）",
			"4": "本机后端不可达或环境错误",
			"5": "用户取消（Ctrl-C）或超时",
		},
	}
}

func writeHelp(w io.Writer) {
	fmt.Fprint(w, `kdown — kamiyadown 统一命令行工具（纯本机模式，与 GUI 共享同一后端、配置与登录态）

用法:
  kdown [全局选项] <命令> [子命令] [选项] [参数]
  kdown                       # 交互终端下进入引导菜单

全局选项:
  --server URL         本机回环后端地址（默认 KAMIYADOWN_SERVER 或 data-dir 配置或 http://127.0.0.1:8098）
  --data-dir DIR       数据目录（用于读取 service-config.json 端口及受管后端锁文件）
  --timeout DUR        单条请求超时（默认 60s；session 中按单条命令生效）
  --no-autostart       禁止在后端未运行时自动拉起受管本机回环后端
  --public             显式以未登录公开模式解析/下载公开免登录样片（不带 Cookie）
  --non-interactive    无人值守模式（绝不阻塞等待输入或输出二维码）
  --yes, -y            显式确认危险/变更操作（delete / logout / startup / quit）
  --no-color           关闭终端 ANSI 颜色（默认自动尊重 NO_COLOR）
  --invert-qr          反转终端二维码极性（适用于不支持背景色的黑白终端）
  --pretty             美化 JSON 输出
  --version, -v        显示版本信息（JSON）
  --help, -h           显示本帮助

常用命令:
  health                          检查本机后端与外部 FFmpeg 状态
  server status|start|stop|quit   查看/拉起/优雅停止本机回环后端
  auth status|login|logout        共享登录态检查、终端方块二维码扫码登录、退出登录
  login / logout                  auth login / auth logout 简写
  parse <input>                   解析 BV/EP/SS/收藏夹/合集/b23.tv/分享文本
  popular                         获取热门视频列表
  inspect <input>                 查看实际可用画质、分辨率、帧率、编码、音轨、字幕与高规格标签
  plan <input...> [选项]          预检下载计划（不创建任务、不静默降档）
  download <input...> [选项]      创建单条或批量下载任务（支持 --batch / --wait / --multitrack）
  queue list|active|show|watch|prioritize|hold|resume|cancel|retry|delete|save|danmaku|reveal|export-csv
  config get|set                  读写下载目录、外部 FFmpeg 路径、并发数、下载档位（normal/fast/ultra/max）与弹幕样式
  startup status|enable|disable   查看或显式开关登录后自启
  session                         JSONL 长连接会话（stdin 逐行请求，stdout 逐行带 id 的 JSON 响应）

退出码:
  0 成功（warnings 可在 data 中查看）
  1 运行/批次部分失败、目标文件已存在（FILE_EXISTS）或请求的媒体轨不可用
  2 参数错误、已移除功能（FEATURE_REMOVED）或 JSON 输入错误
  3 需要登录（AUTH_REQUIRED）或需要 --yes 确认（CONFIRMATION_REQUIRED）
  4 无法连接本机后端或环境错误
  5 用户取消（Ctrl-C）、任务已取消（TASK_CANCELED）或请求超时
`)
}

func newFS(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			name := strings.TrimLeft(a, "-")
			hasEq := strings.Contains(name, "=")
			if hasEq {
				name = strings.SplitN(name, "=", 2)[0]
			}
			flags = append(flags, a)
			if !hasEq {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flags = append(flags, args[i])
						}
					}
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	if err := fs.Parse(append(flags, append([]string{"--"}, pos...)...)); err != nil {
		return nil, err
	}
	return fs.Args(), nil
}

func (r *Runner) cmdHealth(ctx context.Context) Envelope {
	var data map[string]any
	api, err := r.client.DoJSON(ctx, "GET", "/api/health", nil, nil, &data)
	if err != nil {
		return mapErr("health", err)
	}
	if !api.Success {
		return NewErrorEnvelope("health", ExitError, "UNHEALTHY", api.Message, "", data)
	}
	return NewOKEnvelope("health", data)
}

// extractYesFlag extracts explicit --yes / -y ONLY before a literal "--" separator.
// Tokens at or after "--" are preserved verbatim and never treated as confirmation.
func extractYesFlag(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	hasYes := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if a == "--yes" || a == "-y" {
			hasYes = true
			continue
		}
		out = append(out, a)
	}
	return out, hasYes
}

func (r *Runner) cmdServer(ctx context.Context, args []string) Envelope {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "status":
		var data map[string]any
		api, err := r.client.DoJSON(ctx, "GET", "/api/health", nil, nil, &data)
		if err != nil {
			var ue *BackendUnreachableError
			if errors.As(err, &ue) {
				return NewOKEnvelope("server status", map[string]any{"running": false, "server": r.client.BaseURL})
			}
			return mapErr("server status", err)
		}
		return NewOKEnvelope("server status", map[string]any{"running": api.Success, "server": r.client.BaseURL, "health": data})
	case "start":
		started, err := EnsureBackend(ctx, r.client.BaseURL, r.global.DataDir, false)
		if err != nil {
			return mapErr("server start", err)
		}
		var data map[string]any
		_, _ = r.client.DoJSON(ctx, "GET", "/api/health", nil, nil, &data)
		return NewOKEnvelope("server start", map[string]any{"started": started, "running": true, "server": r.client.BaseURL, "health": data})
	case "stop", "quit":
		cmdName := "server " + args[0]
		subArgs, yesFlag := extractYesFlag(args[1:])
		if len(subArgs) > 0 {
			return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_ARGS", "用法：kdown server stop --yes", "", nil)
		}
		if !r.global.Yes && !yesFlag {
			return NewErrorEnvelope(cmdName, ExitAuthOrConfirm, "CONFIRMATION_REQUIRED", "退出本机后端服务需要显式确认", "请附加 --yes 执行", nil)
		}
		wasHeld, targetPID := localBackendStopTarget(r.global.DataDir)
		api, err := r.client.DoJSON(ctx, "POST", "/api/quit", nil, nil, nil)
		if err != nil {
			return mapErr(cmdName, err)
		}
		if !api.Success {
			return NewErrorEnvelope(cmdName, ExitError, "QUIT_FAILED", api.Message, "", nil)
		}
		stopped := false
		if wasHeld {
			var waitErr error
			stopped, waitErr = waitForLocalBackendStop(ctx, r.client.BaseURL, r.global.DataDir, targetPID, 6*time.Second)
			if waitErr != nil {
				return NewErrorEnvelope(cmdName, ExitError, "STOP_TIMEOUT", waitErr.Error(), "后端进程尚未在超时时间内释放锁文件或端口", nil)
			}
		}
		return NewOKEnvelope(cmdName, map[string]any{"message": api.Message, "stopped": stopped})
	default:
		return NewErrorEnvelope("server", ExitUsage, "INVALID_ARGS", "用法：kdown server status|start|stop --yes|quit --yes", "", nil)
	}
}

func localStopDataDir(dataDir string) string {
	if strings.TrimSpace(dataDir) != "" {
		return strings.TrimSpace(dataDir)
	}
	if res, err := ResolveCLIDefaultPaths(""); err == nil {
		return res.DataDir
	}
	return ""
}

func localBackendStopTarget(dataDir string) (held bool, pid int) {
	effectiveDir := localStopDataDir(dataDir)
	if effectiveDir == "" {
		return false, 0
	}
	mutexPath := filepath.Join(effectiveDir, "service.mutex")
	if _, err := os.Stat(mutexPath); err != nil {
		return false, 0
	}
	fl, acquired, lerr := service.TryAcquireFileLock(mutexPath)
	if lerr != nil {
		return false, 0
	}
	if acquired {
		_ = fl.Release()
		return false, 0
	}
	lockPath := filepath.Join(effectiveDir, "backend.lock.json")
	if info, serr := os.Lstat(lockPath); serr == nil && info.Mode().IsRegular() {
		if raw, rerr := os.ReadFile(lockPath); rerr == nil {
			var meta struct {
				App       string `json:"app"`
				Mode      string `json:"mode"`
				DataDirID string `json:"dataDirId"`
				PID       int    `json:"pid"`
			}
			if json.Unmarshal(raw, &meta) == nil && meta.PID > 0 {
				appOK := meta.App == "" || meta.App == service.AppName
				modeOK := meta.Mode == "" || meta.Mode == service.LocalMode
				dirOK := strings.TrimSpace(meta.DataDirID) == "" || meta.DataDirID == service.ComputeDataDirID(effectiveDir)
				if appOK && modeOK && dirOK {
					pid = meta.PID
				}
			}
		}
	}
	return true, pid
}

func waitForLocalBackendStop(ctx context.Context, baseURL, dataDir string, targetPID int, maxWait time.Duration) (bool, error) {
	effectiveDir := localStopDataDir(dataDir)
	if effectiveDir == "" {
		return false, nil
	}
	mutexPath := filepath.Join(effectiveDir, "service.mutex")
	lockPath := filepath.Join(effectiveDir, "backend.lock.json")
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return false, nil
	}
	addr := u.Host
	deadline := time.Now().Add(maxWait)
	for {
		lockFree := false
		if fl, acq, err := service.TryAcquireFileLock(mutexPath); err == nil && acq {
			lockFree = true
			_ = fl.Release()
		}
		_, lockStatErr := os.Lstat(lockPath)
		lockGone := os.IsNotExist(lockStatErr)
		portClosed := false
		conn, dialErr := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if dialErr != nil {
			portClosed = true
		} else {
			_ = conn.Close()
		}
		if lockFree && lockGone && portClosed {
			if targetPID > 0 && targetPID != os.Getpid() {
				rem := time.Until(deadline)
				if rem > 2*time.Second {
					rem = 2 * time.Second
				}
				if rem > 0 {
					_ = waitProcessExit(targetPID, rem)
				}
			}
			return true, nil
		}
		if time.Now().After(deadline) {
			return false, fmt.Errorf("后端退出超时（lockFree=%v, lockGone=%v, portClosed=%v）", lockFree, lockGone, portClosed)
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (r *Runner) cmdAuth(ctx context.Context, args []string) Envelope {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
		args = args[1:]
	}
	switch sub {
	case "status":
		ok, err := r.checkLogin(ctx)
		if err != nil {
			return mapErr("auth status", err)
		}
		return NewOKEnvelope("auth status", map[string]any{"logged_in": ok})
	case "login":
		fs := newFS("auth login")
		force := fs.Bool("force", false, "即使已登录也重新扫码")
		forceQRTTY := fs.Bool("force-qr-tty", false, "仅测试用途：强制在当前 stderr 渲染终端二维码")
		pollMS := fs.Int("poll-ms", 1500, "二维码轮询间隔（毫秒）")
		maxRefresh := fs.Int("max-refresh", 2, "二维码过期最大自动刷新次数")
		if err := fs.Parse(args); err != nil {
			return NewErrorEnvelope("auth login", ExitUsage, "INVALID_ARGS", err.Error(), "", nil)
		}
		res, err := r.runQRLogin(ctx, QRLoginOptions{
			Force:        *force,
			ForceQRTTY:   *forceQRTTY,
			PollInterval: time.Duration(*pollMS) * time.Millisecond,
			MaxRefresh:   *maxRefresh,
			NoColor:      r.global.NoColor,
			InvertQR:     r.global.InvertQR,
			CommandName:  "auth login",
		})
		if err != nil {
			return mapErr("auth login", err)
		}
		return NewOKEnvelope("auth login", res)
	case "logout":
		subArgs, yesFlag := extractYesFlag(args)
		if len(subArgs) > 0 {
			return NewErrorEnvelope("auth logout", ExitUsage, "INVALID_ARGS", "用法：kdown auth logout --yes", "", nil)
		}
		if !r.global.Yes && !yesFlag {
			return NewErrorEnvelope("auth logout", ExitAuthOrConfirm, "CONFIRMATION_REQUIRED", "退出登录会清除与 GUI 共享的登录态，请显式确认", "请附加 --yes 执行", nil)
		}
		api, err := r.client.DoJSON(ctx, "POST", "/api/logout", nil, nil, nil)
		if err != nil {
			return mapErr("auth logout", err)
		}
		if !api.Success {
			return NewErrorEnvelope("auth logout", ExitError, "LOGOUT_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("auth logout", map[string]any{"logged_in": false, "message": api.Message})
	default:
		return NewErrorEnvelope("auth", ExitUsage, "UNKNOWN_SUBCOMMAND", fmt.Sprintf("未知 auth 子命令：%s（可选 status|login|logout）", sub), "", nil)
	}
}

type resolvedEntry struct {
	Bvid     string `json:"bvid"`
	Cid      int    `json:"cid"`
	Epid     int    `json:"epid,omitempty"`
	Page     int    `json:"page"`
	Badge    string `json:"badge"`
	Title    string `json:"title"`
	Owner    string `json:"owner"`
	Cover    string `json:"cover"`
	Duration int    `json:"duration"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

type resolvedInputGroup struct {
	Input   string          `json:"input"`
	Type    string          `json:"type"`
	Value   string          `json:"value"`
	Title   string          `json:"title"`
	Owner   string          `json:"owner"`
	Section string          `json:"section,omitempty"`
	Entries []resolvedEntry `json:"entries"`
}

func (r *Runner) resolveInput(ctx context.Context, raw string, sectionName, episodesSpec string) (*resolvedInputGroup, error) {
	working := strings.TrimSpace(raw)
	if working == "" {
		return nil, errors.New("输入链接或编号不能为空")
	}
	if b23 := ExtractB23URL(working); b23 != "" {
		var loc string
		api, err := r.client.DoJSON(ctx, "GET", "/api/getRedirectedLocation", url.Values{"url": {b23}}, nil, &loc)
		if err != nil {
			return nil, err
		}
		if !api.Success || loc == "" {
			return nil, fmt.Errorf("解析短链接失败：%s", api.Message)
		}
		working = loc
	}
	if mid, sid, ok := ParseCollectionURL(working); ok {
		var firstBvid string
		q := url.Values{"mid": {strconv.Itoa(mid)}, "seasonId": {strconv.Itoa(sid)}}
		api, err := r.client.DoJSON(ctx, "GET", "/api/getSeasonsArchivesListFirstBvid", q, nil, &firstBvid)
		if err != nil {
			return nil, err
		}
		if !api.Success || firstBvid == "" {
			return nil, fmt.Errorf("解析合集失败：%s", api.Message)
		}
		working = firstBvid
	}

	parsed, err := ParseInputID(working)
	if err != nil {
		return nil, err
	}
	grp := &resolvedInputGroup{Input: raw, Type: parsed.Type, Value: parsed.Value}

	switch parsed.Type {
	case "bv":
		var info bilibili.VideoInfo
		q := url.Values{"bvid": {parsed.Value}}
		if r.global.Public {
			q.Set("public", "1")
		}
		api, err := r.client.DoJSON(ctx, "GET", "/api/getVideoInfo", q, nil, &info)
		if err != nil {
			return nil, err
		}
		if !api.Success {
			return nil, errors.New(api.Message)
		}
		grp.Title = info.Title
		grp.Owner = info.Owner.Name
		if len(info.Staff) > 0 && info.Staff[0].Name != "" {
			grp.Owner = info.Staff[0].Name
		}
		cover := info.Pic
		if cover == "" {
			cover = "https://www.bilibili.com/favicon.ico"
		}
		var all []resolvedEntry
		if sectionName != "" && len(info.UgcSeason.Sections) > 0 {
			found := false
			for _, sec := range info.UgcSeason.Sections {
				if strings.EqualFold(sec.Title, sectionName) {
					grp.Section = sec.Title
					idx := 0
					for _, ep := range sec.Episodes {
						for _, p := range ep.Pages {
							idx++
							all = append(all, resolvedEntry{
								Bvid: ep.Bvid, Cid: p.Cid, Page: idx, Badge: strconv.Itoa(idx),
								Title: ep.Title, Owner: grp.Owner, Cover: cover, Duration: p.Duration,
								Width: p.Dimension.Width, Height: p.Dimension.Height,
							})
						}
					}
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("未找到合集分组：%s", sectionName)
			}
		} else {
			for i, p := range info.Pages {
				all = append(all, resolvedEntry{
					Bvid: info.Bvid, Cid: p.Cid, Page: i + 1, Badge: strconv.Itoa(i + 1),
					Title: p.Part, Owner: grp.Owner, Cover: cover, Duration: p.Duration,
					Width: p.Dimension.Width, Height: p.Dimension.Height,
				})
			}
		}
		grp.Entries, err = filterEntries(all, episodesSpec)
		if err != nil {
			return nil, err
		}
	case "ep", "ss":
		q := url.Values{}
		if parsed.Type == "ep" {
			q.Set("epid", parsed.Value)
		} else {
			q.Set("ssid", parsed.Value)
		}
		var info bilibili.SeasonInfo
		api, err := r.client.DoJSON(ctx, "GET", "/api/getSeasonInfo", q, nil, &info)
		if err != nil {
			return nil, err
		}
		if !api.Success {
			return nil, errors.New(api.Message)
		}
		grp.Title = info.Title
		grp.Owner = strings.TrimSpace(info.Actors)
		if grp.Owner == "" {
			grp.Owner = info.Title
		}
		cover := info.Cover
		if cover == "" {
			cover = "https://www.bilibili.com/favicon.ico"
		}
		var eps []bilibili.Episode
		if sectionName != "" {
			found := false
			for _, sec := range info.Section {
				if strings.EqualFold(sec.Title, sectionName) {
					grp.Section = sec.Title
					eps = sec.Episodes
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("未找到剧集分组：%s", sectionName)
			}
		} else {
			eps = info.Episodes
		}
		all := make([]resolvedEntry, 0, len(eps))
		for i, ep := range eps {
			title := ep.LongTitle
			if title == "" {
				title = ep.Title
			}
			epCover := ep.Cover
			if epCover == "" {
				epCover = cover
			}
			all = append(all, resolvedEntry{
				Bvid: ep.Bvid, Cid: ep.Cid, Epid: ep.EffectiveEPID(), Page: i + 1, Badge: ep.Title,
				Title: title, Owner: grp.Owner, Cover: epCover, Duration: ep.Duration,
				Width: ep.Dimension.Width, Height: ep.Dimension.Height,
			})
		}
		grp.Entries, err = filterEntries(all, episodesSpec)
		if err != nil {
			return nil, err
		}
	case "fav":
		var fav bilibili.FavList
		api, err := r.client.DoJSON(ctx, "GET", "/api/getFavList", url.Values{"mediaId": {parsed.Value}}, nil, &fav)
		if err != nil {
			return nil, err
		}
		if !api.Success {
			return nil, errors.New(api.Message)
		}
		if len(fav) == 0 {
			return nil, errors.New("收藏夹中暂无可下载的视频")
		}
		grp.Title = fav[0].Title
		grp.Owner = fav[0].Upper.Name
		all := make([]resolvedEntry, 0, len(fav))
		for i, item := range fav {
			c := item.Cover
			if c == "" {
				c = "https://www.bilibili.com/favicon.ico"
			}
			all = append(all, resolvedEntry{
				Bvid: item.Bvid, Cid: item.Ugc.FirstCid, Page: i + 1, Badge: strconv.Itoa(i + 1),
				Title: item.Title, Owner: item.Upper.Name, Cover: c, Duration: item.Duration,
			})
		}
		grp.Entries, err = filterEntries(all, episodesSpec)
		if err != nil {
			return nil, err
		}
	}
	return grp, nil
}

func filterEntries(all []resolvedEntry, spec string) ([]resolvedEntry, error) {
	if len(all) == 0 {
		return nil, errors.New("未解析到任何分集")
	}
	if strings.TrimSpace(spec) == "" {
		return all, nil
	}
	indices, err := ParseEpisodeSelector(spec, len(all))
	if err != nil {
		return nil, err
	}
	out := make([]resolvedEntry, 0, len(indices))
	for _, idx := range indices {
		out = append(out, all[idx-1])
	}
	return out, nil
}

func (r *Runner) cmdParse(ctx context.Context, args []string) Envelope {
	fs := newFS("parse")
	section := fs.String("section", "", "合集/剧集分组名称")
	episodes := fs.String("episodes", "", "分集选择（例如 all、1、1,3-5）")
	pub := fs.Bool("public", false, "以未登录公开模式解析")
	pos, err := parseInterspersed(fs, args)
	if err != nil || len(pos) != 1 {
		return NewErrorEnvelope("parse", ExitUsage, "INVALID_ARGS", "用法：kdown parse <input> [--section NAME] [--episodes SPEC]", "", nil)
	}
	prevPub := r.global.Public
	if *pub {
		r.global.Public = true
	}
	defer func() { r.global.Public = prevPub }()
	if err := r.ensureLoggedIn(ctx, "parse"); err != nil {
		return mapErr("parse", err)
	}
	grp, err := r.resolveInput(ctx, pos[0], *section, *episodes)
	if err != nil {
		return mapErr("parse", err)
	}
	return NewOKEnvelope("parse", grp)
}

func (r *Runner) cmdPopular(ctx context.Context) Envelope {
	if err := r.ensureLoggedIn(ctx, "popular"); err != nil {
		return mapErr("popular", err)
	}
	var bvids []string
	api, err := r.client.DoJSON(ctx, "GET", "/api/getPopularVideos", nil, nil, &bvids)
	if err != nil {
		return mapErr("popular", err)
	}
	if !api.Success {
		return NewErrorEnvelope("popular", ExitError, "POPULAR_FAILED", api.Message, "", nil)
	}
	return NewOKEnvelope("popular", map[string]any{"bvids": bvids, "count": len(bvids)})
}

func (r *Runner) fetchPlayInfo(ctx context.Context, e resolvedEntry) (*bilibili.PlayInfo, error) {
	q := url.Values{
		"bvid": {e.Bvid},
		"cid":  {strconv.Itoa(e.Cid)},
	}
	if e.Epid > 0 {
		q.Set("epid", strconv.Itoa(e.Epid))
	}
	if r.global.Public {
		q.Set("public", "1")
	}
	var pi bilibili.PlayInfo
	api, err := r.client.DoJSON(ctx, "GET", "/api/getPlayInfo", q, nil, &pi)
	if err != nil {
		return nil, err
	}
	if !api.Success {
		return nil, errors.New(api.Message)
	}
	pi.Normalize()
	return &pi, nil
}

func (r *Runner) cmdInspect(ctx context.Context, args []string) Envelope {
	fs := newFS("inspect")
	section := fs.String("section", "", "分组名称")
	episodes := fs.String("episodes", "1", "分集选择（默认第 1 集）")
	pub := fs.Bool("public", false, "以未登录公开模式探测")
	pos, err := parseInterspersed(fs, args)
	if err != nil || len(pos) != 1 {
		return NewErrorEnvelope("inspect", ExitUsage, "INVALID_ARGS", "用法：kdown inspect <input> [--section NAME] [--episodes SPEC]", "", nil)
	}
	prevPub := r.global.Public
	if *pub {
		r.global.Public = true
	}
	defer func() { r.global.Public = prevPub }()
	if err := r.ensureLoggedIn(ctx, "inspect"); err != nil {
		return mapErr("inspect", err)
	}
	grp, err := r.resolveInput(ctx, pos[0], *section, *episodes)
	if err != nil {
		return mapErr("inspect", err)
	}
	items := make([]map[string]any, 0, len(grp.Entries))
	failedCount := 0
	emptyStreamCount := 0
	usableCount := 0
	for _, e := range grp.Entries {
		pi, err := r.fetchPlayInfo(ctx, e)
		if err != nil {
			failedCount++
			items = append(items, map[string]any{"entry": e, "error": RedactSecrets(err.Error())})
			continue
		}
		cat := BuildStreamCatalog(pi)
		if len(cat.Videos) == 0 && len(cat.Audios) == 0 {
			emptyStreamCount++
		} else {
			usableCount++
		}
		items = append(items, map[string]any{"entry": e, "catalog": cat})
	}
	data := map[string]any{
		"input":         grp.Input,
		"title":         grp.Title,
		"owner":         grp.Owner,
		"total":         len(grp.Entries),
		"usable":        usableCount,
		"failed":        failedCount,
		"empty_streams": emptyStreamCount,
		"entries":       items,
	}
	if usableCount == 0 && failedCount == len(grp.Entries) {
		return newErrorWithData("inspect", ExitError, "INSPECT_FAILED", "所有分集的媒体流探测均失败", "检查 entries 中的错误详情", data)
	}
	if usableCount == 0 {
		return newErrorWithData("inspect", ExitError, "NO_STREAMS_AVAILABLE", "未探测到任何可用的视频或音频流", "检查源站返回或账号权限", data)
	}
	if failedCount > 0 || emptyStreamCount > 0 {
		return newErrorWithData("inspect", ExitError, "PARTIAL_FAILURE",
			fmt.Sprintf("探测部分失败（可用 %d / 失败 %d / 无可用流 %d）", usableCount, failedCount, emptyStreamCount),
			"检查 entries 中的失败分集", data)
	}
	return NewOKEnvelope("inspect", data)
}

func (r *Runner) fetchAllTasks(ctx context.Context) ([]task.TaskInDB, error) {
	const pageSize = 200
	const maxPages = 500
	seen := make(map[int64]bool)
	var all []task.TaskInDB
	for page := 0; page < maxPages; page++ {
		var rows []task.TaskInDB
		q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
		api, err := r.client.DoJSON(ctx, "GET", "/api/getTaskList", q, nil, &rows)
		if err != nil {
			return nil, err
		}
		if !api.Success {
			return nil, errors.New(api.Message)
		}
		for _, row := range rows {
			if row.ID > 0 && seen[row.ID] {
				continue
			}
			if row.ID > 0 {
				seen[row.ID] = true
			}
			all = append(all, row)
		}
		if len(rows) < pageSize {
			break
		}
	}
	return all, nil
}

func (r *Runner) findTasksByIDs(ctx context.Context, wanted map[int64]bool) (map[int64]task.TaskInDB, error) {
	const pageSize = 200
	const maxPages = 500
	found := make(map[int64]task.TaskInDB, len(wanted))
	if len(wanted) == 0 {
		return found, nil
	}
	for page := 0; page < maxPages; page++ {
		var rows []task.TaskInDB
		q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
		api, err := r.client.DoJSON(ctx, "GET", "/api/getTaskList", q, nil, &rows)
		if err != nil {
			return found, err
		}
		if !api.Success {
			return found, errors.New(api.Message)
		}
		for _, row := range rows {
			if wanted[row.ID] {
				found[row.ID] = row
			}
		}
		if len(found) >= len(wanted) || len(rows) < pageSize {
			break
		}
	}
	return found, nil
}

type batchItemResult struct {
	Input       string   `json:"input"`
	Bvid        string   `json:"bvid,omitempty"`
	Cid         int      `json:"cid,omitempty"`
	Title       string   `json:"title,omitempty"`
	OK          bool     `json:"ok"`
	StreamInfo  string   `json:"stream_info,omitempty"`
	OutputExt   string   `json:"output_ext,omitempty"`
	EstBytes    int64    `json:"estimated_bytes,omitempty"`
	Destination string   `json:"destination,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	ErrorCode   string   `json:"error_code,omitempty"`
	Error       string   `json:"error,omitempty"`
}

func (r *Runner) cmdDownload(ctx context.Context, args []string, dryRun bool) Envelope {
	cmdName := "download"
	if dryRun {
		cmdName = "plan"
	}
	fs := newFS(cmdName)
	batchFile := fs.String("batch", "", "批量输入文件（每行一个链接/编号，或 JSON 字符串数组）")
	section := fs.String("section", "", "分组名称")
	episodes := fs.String("episodes", "", "分集选择（all / 1 / 1,3-5）")
	dlType := fs.String("type", "merge", "下载方式：merge|video|audio")
	quality := fs.Int("quality", 0, "清晰度代码（如 120/116/80/64；0 表示最高可用）")
	codec := fs.String("codec", "", "视频编码：hev1|avc1|av01")
	audioPref := fs.String("audio", "", "音轨偏好：hires|dolby|aac 或精确 ID/key")
	container := fs.String("container", "auto", "容器：auto|mp4|mkv")
	includeDanmaku := fs.Bool("danmaku", false, "包含弹幕（MKV 内嵌 danmaku / MP4 外挂 .ass）")
	multiTrack := fs.Bool("multitrack", false, "开启多轨 MKV 封装")
	mtVideos := fs.String("mt-videos", "", "多轨视频 key 列表（逗号分隔）")
	mtAudios := fs.String("mt-audios", "", "多轨音频 key 列表（逗号分隔）")
	mtSubs := fs.String("mt-subtitles", "", "多轨字幕 key 或语言代码列表（逗号分隔）")
	mtDefVideo := fs.String("mt-default-video", "", "多轨默认视频 key")
	mtDefAudio := fs.String("mt-default-audio", "", "多轨默认音频 key")
	mtDefSub := fs.String("mt-default-subtitle", "", "多轨默认字幕 key 或语言代码")
	delivery := fs.String("delivery", "local", "文件去向：仅支持 local")
	allowFallback := fs.Bool("allow-fallback", false, "显式允许所选规格不可用时回退（默认拒绝静默降档）")
	waitDone := fs.Bool("wait", false, "等待所有新建任务完成")
	flagDryRun := fs.Bool("dry-run", false, "仅预检计划，不创建任务")
	maxParallel := fs.Int("max-parallel", 2, "批量预检并发度")
	pub := fs.Bool("public", false, "以未登录公开模式解析/下载公开样片")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_ARGS", err.Error(), "", nil)
	}
	if *flagDryRun {
		dryRun = true
	}
	dmLow := strings.ToLower(strings.TrimSpace(*delivery))
	if dmLow == "staged" || dmLow == "direct" || dmLow == "lan" {
		return featureRemovedEnvelope(cmdName)
	}
	if dmLow != "" && dmLow != "local" {
		return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_ARGS", "无效的 --delivery（当前版本仅支持 local）", "", nil)
	}

	prevPub := r.global.Public
	if *pub {
		r.global.Public = true
	}
	defer func() { r.global.Public = prevPub }()

	inputs := append([]string(nil), pos...)
	if *batchFile != "" {
		raw, err := os.ReadFile(*batchFile)
		if err != nil {
			return NewErrorEnvelope(cmdName, ExitUsage, "BATCH_FILE_ERROR", err.Error(), "", nil)
		}
		trim := strings.TrimSpace(string(raw))
		if strings.HasPrefix(trim, "[") {
			var arr []string
			if err := json.Unmarshal([]byte(trim), &arr); err != nil {
				return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_BATCH_JSON", err.Error(), "", nil)
			}
			inputs = append(inputs, arr...)
		} else {
			for _, line := range strings.Split(trim, "\n") {
				line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
				if line != "" && !strings.HasPrefix(line, "#") {
					inputs = append(inputs, line)
				}
			}
		}
	}
	if len(inputs) == 0 {
		return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_ARGS", "请至少提供一个视频链接/编号或 --batch 文件", "", nil)
	}
	if *dlType != "merge" && *dlType != "video" && *dlType != "audio" {
		return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_ARGS", "无效的 --type（可选 merge|video|audio）", "", nil)
	}
	if *container != "auto" && *container != "mp4" && *container != "mkv" {
		return NewErrorEnvelope(cmdName, ExitUsage, "INVALID_ARGS", "无效的 --container（可选 auto|mp4|mkv）", "", nil)
	}

	if err := r.ensureLoggedIn(ctx, cmdName); err != nil {
		return mapErr(cmdName, err)
	}

	folder := ""
	var fields map[string]string
	if api, err := r.client.DoJSON(ctx, "GET", "/api/getFields", nil, nil, &fields); err == nil && api.Success {
		folder = fields["download_folder"]
	}
	destTxt := DestinationText(folder)

	selOpt := SelectionOptions{
		DownloadType:   *dlType,
		Quality:        *quality,
		Codec:          *codec,
		AudioPref:      *audioPref,
		Container:      *container,
		IncludeDanmaku: *includeDanmaku,
		AllowFallback:  *allowFallback,
	}

	if *maxParallel < 1 {
		*maxParallel = 1
	} else if *maxParallel > 8 {
		*maxParallel = 8
	}
	var mu sync.Mutex
	var results []batchItemResult
	var toCreate []task.TaskInDB
	sem := make(chan struct{}, *maxParallel)
	var wg sync.WaitGroup
	for _, inp := range inputs {
		inp := inp
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				results = append(results, batchItemResult{Input: inp, OK: false, ErrorCode: "CANCELED", Error: "操作已取消"})
				mu.Unlock()
				return
			}
			grp, err := r.resolveInput(ctx, inp, *section, *episodes)
			if err != nil {
				mu.Lock()
				results = append(results, batchItemResult{Input: inp, OK: false, ErrorCode: "PARSE_FAILED", Error: RedactSecrets(err.Error())})
				mu.Unlock()
				return
			}
			for _, e := range grp.Entries {
				pi, err := r.fetchPlayInfo(ctx, e)
				if err != nil {
					mu.Lock()
					results = append(results, batchItemResult{Input: inp, Bvid: e.Bvid, Cid: e.Cid, Title: e.Title, OK: false, ErrorCode: "PLAYINFO_FAILED", Error: RedactSecrets(err.Error())})
					mu.Unlock()
					continue
				}
				if *multiTrack {
					vKeys := splitCSV(*mtVideos)
					aKeys := splitCSV(*mtAudios)
					sKeys := splitCSV(*mtSubs)
					mtSpec, merr := BuildMultiTrackSpec(pi, vKeys, aKeys, sKeys, *mtDefVideo, *mtDefAudio, *mtDefSub)
					if merr != nil {
						mu.Lock()
						results = append(results, batchItemResult{Input: inp, Bvid: e.Bvid, Cid: e.Cid, Title: e.Title, OK: false, ErrorCode: "STREAM_UNAVAILABLE", Error: merr.Error()})
						mu.Unlock()
						continue
					}
					item := task.TaskInDB{
						TaskInitOption: task.TaskInitOption{
							Bvid: e.Bvid, Cid: e.Cid, Epid: e.Epid, Format: common.MediaFormat(80),
							Title: e.Title + " [多轨MKV]", Owner: e.Owner, Cover: e.Cover,
							OutputExt: ".mkv", StreamInfo: "多轨 MKV", IncludeDanmaku: *includeDanmaku,
							DeliveryMode: "local", Duration: pi.Dash.Duration, DownloadType: "merge",
							MultiTrack: mtSpec,
						},
					}
					mu.Lock()
					toCreate = append(toCreate, item)
					results = append(results, batchItemResult{Input: inp, Bvid: e.Bvid, Cid: e.Cid, Title: item.Title, OK: true, StreamInfo: item.StreamInfo, OutputExt: ".mkv", Destination: destTxt})
					mu.Unlock()
					continue
				}

				sel, serr := ResolveSelection(pi, selOpt)
				if serr != nil {
					mu.Lock()
					results = append(results, batchItemResult{Input: inp, Bvid: e.Bvid, Cid: e.Cid, Title: e.Title, OK: false, ErrorCode: "STREAM_UNAVAILABLE", Error: serr.Error()})
					mu.Unlock()
					continue
				}
				var vURL, aURL, vCodec, aCodec, vLabel, aLabel string
				var vBack, aBack []string
				var vBW, aBW, vW, vH, aID int
				var fmtID common.MediaFormat = 80
				if sel.Video != nil {
					vURL, vBack, vCodec, vLabel, vBW, vW, vH, fmtID = sel.Video.BaseURL, sel.Video.BackupURL, sel.Video.Codecs, sel.VideoLabel, sel.Video.Bandwidth, sel.Video.Width, sel.Video.Height, sel.Video.ID
				}
				if sel.Audio != nil {
					aURL, aBack, aID, aCodec, aLabel, aBW = sel.Audio.BaseURL, sel.Audio.BackupURL, int(sel.Audio.ID), sel.Audio.Codecs, sel.AudioLabel, sel.Audio.Bandwidth
				}
				title := e.Title
				if grp.Title != "" && grp.Title != e.Title && len(grp.Entries) > 1 {
					title = fmt.Sprintf("[%s] %s", grp.Title, e.Title)
				}
				item := task.TaskInDB{
					TaskInitOption: task.TaskInitOption{
						Bvid: e.Bvid, Cid: e.Cid, Epid: e.Epid, Format: fmtID,
						Title: title, Owner: e.Owner, Cover: e.Cover,
						Video: vURL, VideoBackupURLs: vBack, VideoCodec: vCodec, VideoLabel: vLabel, VideoBitrate: vBW, VideoWidth: vW, VideoHeight: vH,
						Audio: aURL, AudioBackupURLs: aBack, AudioID: aID, AudioCodec: aCodec, AudioLabel: aLabel, AudioBitrate: aBW,
						OutputExt: sel.OutputExt, StreamInfo: sel.StreamInfo, IncludeDanmaku: *dlType != "audio" && *includeDanmaku,
						DeliveryMode:   "local",
						EstimatedBytes: sel.EstimatedSize, Duration: pi.Dash.Duration, DownloadType: *dlType,
					},
				}
				mu.Lock()
				toCreate = append(toCreate, item)
				results = append(results, batchItemResult{Input: inp, Bvid: e.Bvid, Cid: e.Cid, Title: title, OK: true, StreamInfo: sel.StreamInfo, OutputExt: sel.OutputExt, EstBytes: sel.EstimatedSize, Destination: destTxt, Warnings: sel.Warnings})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	failed := 0
	for _, res := range results {
		if !res.OK {
			failed++
		}
	}

	if dryRun || len(toCreate) == 0 {
		data := map[string]any{
			"dry_run": dryRun,
			"total":   len(results),
			"ready":   len(toCreate),
			"failed":  failed,
			"items":   results,
		}
		if failed > 0 && len(toCreate) == 0 {
			return newErrorWithData(cmdName, ExitError, "STREAM_UNAVAILABLE", "没有可创建的有效下载项", "检查 items 中的错误原因；如需自动回退可传 --allow-fallback", data)
		}
		if failed > 0 {
			return newErrorWithData(cmdName, ExitError, "PARTIAL_FAILURE", fmt.Sprintf("预检完成，但有 %d 项失败", failed), "", data)
		}
		return NewOKEnvelope(cmdName, data)
	}

	var createData map[string]any
	api, err := r.client.DoJSON(ctx, "POST", "/api/createTask", nil, toCreate, &createData)
	if err != nil {
		return mapErr(cmdName, err)
	}
	if !api.Success {
		return NewErrorEnvelope(cmdName, ExitError, "CREATE_TASK_FAILED", api.Message, "", createData)
	}
	var createReceipt struct {
		TaskIDs []int64          `json:"taskIds"`
		Tasks   []map[string]any `json:"tasks"`
	}
	if len(api.Data) > 0 && string(api.Data) != "null" {
		_ = json.Unmarshal(api.Data, &createReceipt)
	}

	preCreateFailed := failed
	var waited []task.TaskInDB
	var taskResults []map[string]any
	doneCount, errCount, cancelCount := 0, 0, 0
	if *waitDone {
		if len(createReceipt.TaskIDs) == 0 {
			return newErrorWithData(cmdName, ExitError, "CREATE_RECEIPT_MISSING",
				"后端未返回精确任务编号（taskIds），无法安全等待并核对任务结果",
				"请确认后端版本支持 taskIds 回执",
				map[string]any{"created": len(toCreate), "create_result": createData})
		}
		waited, doneCount, errCount, cancelCount, err = r.waitForExactTaskIDs(ctx, createReceipt.TaskIDs)
		if err != nil {
			return mapErr(cmdName, err)
		}
		for _, t := range waited {
			taskResults = append(taskResults, map[string]any{
				"id":            t.ID,
				"bvid":          t.Bvid,
				"cid":           t.Cid,
				"status":        t.Status,
				"error_message": RedactSecrets(t.ErrorMessage),
			})
		}
	}

	data := map[string]any{
		"created":  len(toCreate),
		"task_ids": createReceipt.TaskIDs,
		"failed":   preCreateFailed + errCount,
		"items":    results,
	}
	if *waitDone {
		data["succeeded"] = doneCount
		data["canceled"] = cancelCount
		data["task_results"] = taskResults
	}
	if len(createData) > 0 {
		data["create_result"] = createData
	}
	if len(waited) > 0 {
		data["tasks"] = sanitizeTaskRows(waited)
	}
	if preCreateFailed == 0 && errCount == 0 && cancelCount == 0 {
		return NewOKEnvelope(cmdName, data)
	}
	if preCreateFailed == 0 && errCount == 0 && cancelCount > 0 {
		code := "TASK_CANCELED"
		msg := fmt.Sprintf("有 %d 项任务已取消", cancelCount)
		if doneCount > 0 {
			code = "PARTIAL_CANCELED"
			msg = fmt.Sprintf("批次部分取消（成功 %d / 取消 %d）", doneCount, cancelCount)
		}
		return newErrorWithData(cmdName, ExitCanceledOrTimeout, code, msg, "", data)
	}
	code := "PARTIAL_FAILURE"
	msg := fmt.Sprintf("批次存在 %d 项失败", preCreateFailed+errCount)
	if doneCount == 0 && cancelCount == 0 && preCreateFailed == 0 && errCount > 0 {
		code = "TASK_FAILED"
		msg = fmt.Sprintf("任务执行失败（%d 项）", errCount)
	} else if cancelCount > 0 {
		msg = fmt.Sprintf("批次存在失败或取消（成功 %d / 失败 %d / 取消 %d）", doneCount, preCreateFailed+errCount, cancelCount)
	}
	return newErrorWithData(cmdName, ExitError, code, msg, "", data)
}

func (r *Runner) waitForExactTaskIDs(ctx context.Context, taskIDs []int64) (waited []task.TaskInDB, doneCount, errCount, cancelCount int, err error) {
	wanted := make(map[int64]bool, len(taskIDs))
	for _, id := range taskIDs {
		if id > 0 {
			wanted[id] = true
		}
	}
	for {
		found, ferr := r.findTasksByIDs(ctx, wanted)
		if ferr != nil {
			if errors.Is(ferr, context.Canceled) || errors.Is(ferr, context.DeadlineExceeded) {
				return nil, 0, 0, 0, ferr
			}
			var authErr *AuthRequiredError
			if errors.As(ferr, &authErr) {
				return nil, 0, 0, 0, ferr
			}
		} else {
			pending := 0
			missing := 0
			ordered := make([]task.TaskInDB, 0, len(taskIDs))
			for _, id := range taskIDs {
				t, ok := found[id]
				if !ok {
					missing++
					continue
				}
				ordered = append(ordered, t)
				if t.Status == "waiting" || t.Status == "running" {
					pending++
				}
			}
			if missing == 0 && pending == 0 {
				for _, t := range ordered {
					switch t.Status {
					case "done":
						doneCount++
					case "canceled":
						cancelCount++
					default:
						errCount++
					}
				}
				return ordered, doneCount, errCount, cancelCount, nil
			}
		}
		fmt.Fprintf(r.env.Stderr, "等待任务完成…（共 %d 项）\n", len(taskIDs))
		select {
		case <-ctx.Done():
			return nil, 0, 0, 0, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func sanitizeTaskRows(rows []task.TaskInDB) []task.TaskInDB {
	out := make([]task.TaskInDB, len(rows))
	for i, row := range rows {
		row.Audio = ""
		row.Video = ""
		row.AudioBackupURLs = nil
		row.VideoBackupURLs = nil
		row.ErrorMessage = RedactSecrets(row.ErrorMessage)
		row.ThrottleReason = RedactSecrets(row.ThrottleReason)
		out[i] = row
	}
	return out
}

func (r *Runner) cmdQueue(ctx context.Context, args []string) Envelope {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		fs := newFS("queue list")
		status := fs.String("status", "all", "状态筛选：all|active|done|error|canceled")
		query := fs.String("query", "", "按标题或发布者搜索")
		page := fs.Int("page", 0, "页码（从 0 开始）")
		pageSize := fs.Int("page-size", 60, "每页条数")
		all := fs.Bool("all", false, "拉取全部历史分页记录")
		if err := fs.Parse(rest); err != nil {
			return NewErrorEnvelope("queue list", ExitUsage, "INVALID_ARGS", err.Error(), "", nil)
		}
		var rows []task.TaskInDB
		if *all {
			var err error
			rows, err = r.fetchAllTasks(ctx)
			if err != nil {
				return mapErr("queue list", err)
			}
		} else {
			q := url.Values{"page": {strconv.Itoa(*page)}, "pageSize": {strconv.Itoa(*pageSize)}}
			api, err := r.client.DoJSON(ctx, "GET", "/api/getTaskList", q, nil, &rows)
			if err != nil {
				return mapErr("queue list", err)
			}
			if !api.Success {
				return NewErrorEnvelope("queue list", ExitError, "LIST_FAILED", api.Message, "", nil)
			}
		}
		qLow := strings.ToLower(strings.TrimSpace(*query))
		filtered := make([]task.TaskInDB, 0, len(rows))
		for _, row := range sanitizeTaskRows(rows) {
			matchSt := *status == "all" || (*status == "active" && (row.Status == "waiting" || row.Status == "running")) || string(row.Status) == *status
			matchQ := qLow == "" || strings.Contains(strings.ToLower(row.Title+" "+row.Owner), qLow)
			if matchSt && matchQ {
				filtered = append(filtered, row)
			}
		}
		return NewOKEnvelope("queue list", map[string]any{"count": len(filtered), "tasks": filtered})
	case "active":
		var snaps []task.Snapshot
		api, err := r.client.DoJSON(ctx, "GET", "/api/getActiveTask", nil, nil, &snaps)
		if err != nil {
			return mapErr("queue active", err)
		}
		if !api.Success {
			return NewErrorEnvelope("queue active", ExitError, "ACTIVE_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("queue active", map[string]any{"count": len(snaps), "tasks": snaps})
	case "show":
		if len(rest) != 1 {
			return NewErrorEnvelope("queue show", ExitUsage, "INVALID_ARGS", "用法：kdown queue show <id>", "", nil)
		}
		id, err := strconv.ParseInt(rest[0], 10, 64)
		if err != nil || id <= 0 {
			return NewErrorEnvelope("queue show", ExitUsage, "INVALID_ID", "无效的任务编号", "", nil)
		}
		found, err := r.findTasksByIDs(ctx, map[int64]bool{id: true})
		if err != nil {
			return mapErr("queue show", err)
		}
		row, ok := found[id]
		if !ok {
			return NewErrorEnvelope("queue show", ExitError, "NOT_FOUND", fmt.Sprintf("未找到任务 #%d", id), "", nil)
		}
		row = sanitizeTaskRows([]task.TaskInDB{row})[0]
		return NewOKEnvelope("queue show", map[string]any{
			"task":        row,
			"destination": DestinationText(row.Folder),
		})
	case "watch":
		fs := newFS("queue watch")
		id := fs.Int64("id", 0, "监听指定任务 ID（0 为全部活跃任务）")
		interval := fs.Duration("interval", time.Second, "轮询间隔")
		if err := fs.Parse(rest); err != nil {
			return NewErrorEnvelope("queue watch", ExitUsage, "INVALID_ARGS", err.Error(), "", nil)
		}
		for {
			var snaps []task.Snapshot
			api, err := r.client.DoJSON(ctx, "GET", "/api/getActiveTask", nil, nil, &snaps)
			if err != nil {
				return mapErr("queue watch", err)
			}
			if !api.Success {
				return NewErrorEnvelope("queue watch", ExitError, "WATCH_FAILED", api.Message, "", nil)
			}
			active := 0
			for _, s := range snaps {
				if *id > 0 && s.ID != *id {
					continue
				}
				if s.Status == "waiting" || s.Status == "running" {
					active++
					fmt.Fprintf(r.env.Stderr, "[#%d] %s %.0f%%\n", s.ID, s.Status, s.VideoProgress*100)
				}
			}
			if active == 0 {
				return NewOKEnvelope("queue watch", map[string]any{"done": true, "tasks": snaps})
			}
			select {
			case <-ctx.Done():
				return mapErr("queue watch", ctx.Err())
			case <-time.After(*interval):
			}
		}
	case "prioritize", "hold", "resume", "cancel":
		if len(rest) != 1 {
			return NewErrorEnvelope("queue "+sub, ExitUsage, "INVALID_ARGS", fmt.Sprintf("用法：kdown queue %s <id>", sub), "", nil)
		}
		endpoint := map[string]string{
			"prioritize": "/api/prioritizeTask",
			"hold":       "/api/holdTask",
			"resume":     "/api/resumeTask",
			"cancel":     "/api/cancelTask",
		}[sub]
		var out any
		api, err := r.client.DoJSON(ctx, "POST", endpoint, url.Values{"id": {rest[0]}}, nil, &out)
		if err != nil {
			return mapErr("queue "+sub, err)
		}
		if !api.Success {
			return NewErrorEnvelope("queue "+sub, ExitError, "QUEUE_ACTION_FAILED", api.Message, "", out)
		}
		return NewOKEnvelope("queue "+sub, map[string]any{"message": api.Message, "result": out})
	case "delete":
		subArgs, yesFlag := extractYesFlag(rest)
		if len(subArgs) != 1 || subArgs[0] == "--" || strings.HasPrefix(subArgs[0], "-") {
			return NewErrorEnvelope("queue delete", ExitUsage, "INVALID_ARGS", "用法：kdown queue delete <id> --yes", "", nil)
		}
		if !r.global.Yes && !yesFlag {
			return NewErrorEnvelope("queue delete", ExitAuthOrConfirm, "CONFIRMATION_REQUIRED", "删除任务记录与本地文件需要显式确认", "请附加 --yes 执行", nil)
		}
		api, err := r.client.DoJSON(ctx, "POST", "/api/deleteTask", url.Values{"id": {subArgs[0]}}, nil, nil)
		if err != nil {
			return mapErr("queue delete", err)
		}
		if !api.Success {
			return NewErrorEnvelope("queue delete", ExitError, "DELETE_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("queue delete", map[string]any{"message": api.Message})
	case "retry":
		return r.cmdQueueRetry(ctx, rest)
	case "save":
		fs := newFS("queue save")
		outPath := fs.String("out", "", "输出文件路径（必填）")
		overwrite := fs.Bool("overwrite", false, "显式允许覆盖已存在的目标文件")
		pos, err := parseInterspersed(fs, rest)
		if err != nil || len(pos) != 1 || *outPath == "" {
			return NewErrorEnvelope("queue save", ExitUsage, "INVALID_ARGS", "用法：kdown queue save <id> --out <path> [--overwrite]", "", nil)
		}
		n, err := r.client.DownloadToFile(ctx, "/api/downloadVideo", url.Values{"id": {pos[0]}}, *outPath, DownloadFileOptions{
			Overwrite:    *overwrite,
			ExpectedKind: ContentMedia,
		})
		if err != nil {
			return mapErr("queue save", err)
		}
		return NewOKEnvelope("queue save", map[string]any{"id": pos[0], "out": *outPath, "bytes": n})
	case "danmaku":
		fs := newFS("queue danmaku")
		outPath := fs.String("out", "", "输出 ASS 文件路径（必填）")
		overwrite := fs.Bool("overwrite", false, "显式允许覆盖已存在的目标文件")
		pos, err := parseInterspersed(fs, rest)
		if err != nil || len(pos) != 1 || *outPath == "" {
			return NewErrorEnvelope("queue danmaku", ExitUsage, "INVALID_ARGS", "用法：kdown queue danmaku <id> --out <path> [--overwrite]", "", nil)
		}
		n, err := r.client.DownloadToFile(ctx, "/api/downloadDanmaku", url.Values{"id": {pos[0]}}, *outPath, DownloadFileOptions{
			Overwrite:    *overwrite,
			ExpectedKind: ContentDanmakuASS,
		})
		if err != nil {
			return mapErr("queue danmaku", err)
		}
		return NewOKEnvelope("queue danmaku", map[string]any{"id": pos[0], "out": *outPath, "bytes": n})
	case "reveal":
		if len(rest) != 1 {
			return NewErrorEnvelope("queue reveal", ExitUsage, "INVALID_ARGS", "用法：kdown queue reveal <id>", "", nil)
		}
		api, err := r.client.DoJSON(ctx, "GET", "/api/showFile", url.Values{"id": {rest[0]}}, nil, nil)
		if err != nil {
			return mapErr("queue reveal", err)
		}
		if !api.Success {
			return NewErrorEnvelope("queue reveal", ExitError, "REVEAL_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("queue reveal", map[string]any{"message": api.Message})
	case "export-csv":
		return r.cmdQueueExportCSV(ctx, rest)
	default:
		return NewErrorEnvelope("queue", ExitUsage, "UNKNOWN_SUBCOMMAND", fmt.Sprintf("未知 queue 子命令：%s", sub), "", nil)
	}
}

func inferAudioPrefForRetry(t task.TaskInDB) string {
	if t.DownloadType == "video" {
		return ""
	}
	if t.AudioID > 0 {
		return strconv.Itoa(t.AudioID)
	}
	lowCodec := strings.ToLower(strings.TrimSpace(t.AudioCodec))
	if strings.Contains(lowCodec, "flac") || strings.Contains(t.StreamInfo, "Hi-Res") {
		return "hires"
	}
	if strings.Contains(lowCodec, "ec-3") || strings.Contains(lowCodec, "ac-3") || strings.Contains(t.StreamInfo, "杜比") {
		return "dolby"
	}
	if strings.Contains(t.StreamInfo, "192K") {
		return "30280"
	}
	if strings.Contains(t.StreamInfo, "132K") {
		return "30232"
	}
	if strings.Contains(t.StreamInfo, "64K") {
		return "30216"
	}
	if strings.Contains(lowCodec, "mp4a") {
		return "aac"
	}
	return ""
}

func inferContainerForRetry(t task.TaskInDB) string {
	switch strings.ToLower(t.EffectiveOutputExt()) {
	case ".mkv":
		return "mkv"
	case ".mp4", ".m4a":
		return "mp4"
	default:
		return "auto"
	}
}

func (r *Runner) cmdQueueRetry(ctx context.Context, args []string) Envelope {
	fs := newFS("queue retry")
	failedOnly := fs.Bool("failed", false, "重试所有失败项")
	delivery := fs.String("delivery", "", "可选覆盖交付模式：仅支持 local")
	allowFallback := fs.Bool("allow-fallback", false, "显式允许原规格不可用时回退（默认严格拒绝静默降档）")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return NewErrorEnvelope("queue retry", ExitUsage, "INVALID_ARGS", err.Error(), "", nil)
	}
	dmLow := strings.ToLower(strings.TrimSpace(*delivery))
	if dmLow == "staged" || dmLow == "direct" || dmLow == "lan" {
		return featureRemovedEnvelope("queue retry")
	}
	if dmLow != "" && dmLow != "local" {
		return NewErrorEnvelope("queue retry", ExitUsage, "INVALID_ARGS", "无效的 --delivery（当前版本仅支持 local）", "", nil)
	}
	var targetID int64
	if !*failedOnly {
		if len(pos) != 1 {
			return NewErrorEnvelope("queue retry", ExitUsage, "INVALID_ARGS", "用法：kdown queue retry <id> 或 kdown queue retry --failed", "", nil)
		}
		id, err := strconv.ParseInt(pos[0], 10, 64)
		if err != nil || id <= 0 {
			return NewErrorEnvelope("queue retry", ExitUsage, "INVALID_ID", "无效的任务编号", "", nil)
		}
		targetID = id
	}
	rows, err := r.fetchAllTasks(ctx)
	if err != nil {
		return mapErr("queue retry", err)
	}
	var targets []task.TaskInDB
	var matchedNonError *task.TaskInDB
	for _, row := range rows {
		if *failedOnly {
			if row.Status == "error" {
				targets = append(targets, row)
			}
		} else if row.ID == targetID {
			if row.Status != "error" {
				cp := row
				matchedNonError = &cp
			} else {
				targets = append(targets, row)
			}
			break
		}
	}
	if !*failedOnly {
		if matchedNonError != nil {
			return NewErrorEnvelope("queue retry", ExitError, "NON_ERROR_TASK",
				fmt.Sprintf("任务 #%d 当前状态为 %s，仅失败（error）任务允许重试", matchedNonError.ID, matchedNonError.Status),
				"不会重下已完成、取消或进行中的任务",
				map[string]any{
					"created":           0,
					"skipped_non_error": 1,
					"task_id":           matchedNonError.ID,
					"status":            matchedNonError.Status,
				})
		}
		if len(targets) == 0 {
			return NewErrorEnvelope("queue retry", ExitError, "NOT_FOUND", fmt.Sprintf("未找到任务 #%d", targetID), "", nil)
		}
	} else if len(targets) == 0 {
		return NewOKEnvelope("queue retry", map[string]any{"created": 0, "skipped_non_error": 0, "message": "没有匹配的失败任务"})
	}

	var batch []task.TaskInDB
	var unretryable []map[string]any
	for _, t := range targets {
		pi, err := r.fetchPlayInfo(ctx, resolvedEntry{Bvid: t.Bvid, Cid: t.Cid, Epid: t.Epid})
		if err != nil {
			unretryable = append(unretryable, map[string]any{"id": t.ID, "title": t.Title, "reason": RedactSecrets(err.Error())})
			continue
		}
		if t.MultiTrack != nil && len(t.MultiTrack.Tracks) > 0 {
			freshMT, merr := ReResolveMultiTrackSpec(pi, t.MultiTrack)
			if merr != nil {
				unretryable = append(unretryable, map[string]any{"id": t.ID, "title": t.Title, "reason": merr.Error()})
				continue
			}
			batch = append(batch, task.TaskInDB{
				TaskInitOption: task.TaskInitOption{
					Bvid: t.Bvid, Cid: t.Cid, Epid: t.Epid, Format: t.Format,
					Title: t.Title, Owner: t.Owner, Cover: t.Cover,
					OutputExt: ".mkv", StreamInfo: firstNonEmpty(t.StreamInfo, "多轨 MKV"),
					IncludeDanmaku: t.IncludeDanmaku,
					RetryOf:        t.ID, DeliveryMode: "local",
					Duration: t.Duration, DownloadType: "merge",
					MultiTrack: freshMT,
				},
			})
			continue
		}

		dlType := t.DownloadType
		if dlType == "" {
			dlType = "merge"
		}
		wantQ := int(t.Format)
		wantCodec := ""
		if dlType == "audio" {
			wantQ = 0
		} else {
			wantCodec = t.VideoCodec
		}
		audioPref := inferAudioPrefForRetry(t)
		container := inferContainerForRetry(t)
		sel, serr := ResolveSelection(pi, SelectionOptions{
			DownloadType:   dlType,
			Quality:        wantQ,
			Codec:          wantCodec,
			AudioPref:      audioPref,
			Container:      container,
			IncludeDanmaku: dlType != "audio" && t.IncludeDanmaku,
			AllowFallback:  *allowFallback,
		})
		if serr != nil {
			unretryable = append(unretryable, map[string]any{"id": t.ID, "title": t.Title, "reason": serr.Error()})
			continue
		}
		if !*allowFallback && t.OutputExt != "" && !strings.EqualFold(sel.OutputExt, t.EffectiveOutputExt()) {
			unretryable = append(unretryable, map[string]any{
				"id":     t.ID,
				"title":  t.Title,
				"reason": fmt.Sprintf("原容器 %s 无法按原规格重建（当前为 %s）；如需回退请显式传入 --allow-fallback", t.EffectiveOutputExt(), sel.OutputExt),
			})
			continue
		}
		nt := task.TaskInDB{
			TaskInitOption: task.TaskInitOption{
				Bvid: t.Bvid, Cid: t.Cid, Epid: t.Epid, Format: t.Format,
				Title: t.Title, Owner: t.Owner, Cover: t.Cover,
				OutputExt: sel.OutputExt, StreamInfo: sel.StreamInfo, IncludeDanmaku: dlType != "audio" && t.IncludeDanmaku,
				RetryOf: t.ID, DeliveryMode: "local",
				EstimatedBytes: sel.EstimatedSize, Duration: t.Duration, DownloadType: dlType,
			},
		}
		if sel.Video != nil {
			nt.Format = sel.Video.ID
			nt.Video, nt.VideoBackupURLs = sel.Video.BaseURL, sel.Video.BackupURL
			nt.VideoCodec, nt.VideoLabel, nt.VideoBitrate = sel.Video.Codecs, sel.VideoLabel, sel.Video.Bandwidth
			nt.VideoWidth, nt.VideoHeight = sel.Video.Width, sel.Video.Height
		}
		if sel.Audio != nil {
			nt.Audio, nt.AudioBackupURLs = sel.Audio.BaseURL, sel.Audio.BackupURL
			nt.AudioID, nt.AudioCodec, nt.AudioLabel, nt.AudioBitrate = int(sel.Audio.ID), sel.Audio.Codecs, sel.AudioLabel, sel.Audio.Bandwidth
		}
		batch = append(batch, nt)
	}
	if len(batch) == 0 {
		return NewErrorEnvelope("queue retry", ExitError, "UNRETRYABLE", "没有可重试的任务", "查看 unretryable 中的具体原因；如需回退可显式传入 --allow-fallback", map[string]any{"unretryable": unretryable})
	}
	var receipt map[string]any
	cAPI, err := r.client.DoJSON(ctx, "POST", "/api/createTask", nil, batch, &receipt)
	if err != nil {
		return mapErr("queue retry", err)
	}
	if !cAPI.Success {
		return NewErrorEnvelope("queue retry", ExitError, "RETRY_FAILED", cAPI.Message, "", receipt)
	}
	data := map[string]any{"receipt": receipt, "unretryable": unretryable}
	if len(unretryable) > 0 {
		return newErrorWithData("queue retry", ExitError, "PARTIAL_FAILURE",
			fmt.Sprintf("已提交 %d 项重试，但有 %d 项不可重试", len(batch), len(unretryable)),
			"查看 unretryable 中的原因", data)
	}
	return NewOKEnvelope("queue retry", data)
}

func (r *Runner) cmdQueueExportCSV(ctx context.Context, args []string) Envelope {
	fs := newFS("queue export-csv")
	status := fs.String("status", "all", "状态筛选")
	query := fs.String("query", "", "标题或发布者筛选")
	outPath := fs.String("out", "", "CSV 输出路径（必填）")
	overwrite := fs.Bool("overwrite", false, "显式允许覆盖已存在的 CSV 文件")
	if _, err := parseInterspersed(fs, args); err != nil || *outPath == "" {
		return NewErrorEnvelope("queue export-csv", ExitUsage, "INVALID_ARGS", "用法：kdown queue export-csv --out <path> [--status S] [--query Q] [--overwrite]", "", nil)
	}
	if err := ValidateFileDestination(*outPath, *overwrite); err != nil {
		return mapErr("queue export-csv", err)
	}
	rows, err := r.fetchAllTasks(ctx)
	if err != nil {
		return mapErr("queue export-csv", err)
	}
	dir := filepath.Dir(*outPath)
	if dir == "" {
		dir = "."
	}
	if dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return mapErr("queue export-csv", err)
		}
	}
	if err := ValidateFileDestination(*outPath, *overwrite); err != nil {
		return mapErr("queue export-csv", err)
	}
	f, err := os.CreateTemp(dir, ".kdown-csv-*.tmp")
	if err != nil {
		return mapErr("queue export-csv", err)
	}
	tmpPath := f.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	w := csv.NewWriter(f)
	if err := w.Write([]string{"id", "title", "owner", "status", "delivery_mode", "output_ext", "stream_info", "duration", "create_at"}); err != nil {
		_ = f.Close()
		return mapErr("queue export-csv", err)
	}
	qLow := strings.ToLower(strings.TrimSpace(*query))
	count := 0
	for _, row := range rows {
		matchSt := *status == "all" || (*status == "active" && (row.Status == "waiting" || row.Status == "running")) || string(row.Status) == *status
		matchQ := qLow == "" || strings.Contains(strings.ToLower(row.Title+" "+row.Owner), qLow)
		if !matchSt || !matchQ {
			continue
		}
		if err := w.Write([]string{
			strconv.FormatInt(row.ID, 10),
			EscapeCSVCell(row.Title),
			EscapeCSVCell(row.Owner),
			EscapeCSVCell(string(row.Status)),
			EscapeCSVCell(row.DeliveryMode),
			EscapeCSVCell(row.OutputExt),
			EscapeCSVCell(row.StreamInfo),
			strconv.Itoa(row.Duration),
			row.CreateAt.Format(time.RFC3339),
		}); err != nil {
			_ = f.Close()
			return mapErr("queue export-csv", err)
		}
		count++
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = f.Close()
		return mapErr("queue export-csv", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return mapErr("queue export-csv", err)
	}
	if err := f.Close(); err != nil {
		return mapErr("queue export-csv", err)
	}
	if err := ctx.Err(); err != nil {
		return mapErr("queue export-csv", err)
	}
	if err := CommitTempFile(tmpPath, *outPath, *overwrite); err != nil {
		return mapErr("queue export-csv", err)
	}
	committed = true
	return NewOKEnvelope("queue export-csv", map[string]any{"out": *outPath, "rows": count})
}

func (r *Runner) cmdConfig(ctx context.Context, args []string) Envelope {
	if len(args) == 0 || args[0] == "get" {
		var fields map[string]string
		api, err := r.client.DoJSON(ctx, "GET", "/api/getFields", nil, nil, &fields)
		if err != nil {
			return mapErr("config get", err)
		}
		if !api.Success {
			return NewErrorEnvelope("config get", ExitError, "CONFIG_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("config get", fields)
	}
	if args[0] == "set" {
		fs := newFS("config set")
		folder := fs.String("folder", "", "默认下载目录")
		ffmpegPath := fs.String("ffmpeg", "", "外部 FFmpeg 可执行文件路径（传 empty 或 clear 可清除）")
		concurrent := fs.Int("concurrent", 0, "同时下载任务数（1..8）")
		tier := fs.String("tier", "", "下载档位：normal(1)|fast(4)|ultra(8)|max(16)")
		threads := fs.Int("threads", 0, "单任务并发连接上限（1..16）")
		dmOpacity := fs.String("danmaku-opacity", "", "弹幕不透明度（0.1..1.0）")
		dmArea := fs.String("danmaku-area", "", "弹幕显示区域（0.2..1.0）")
		dmScale := fs.String("danmaku-font-scale", "", "弹幕字号缩放（0.5..2.5）")
		dmOverlap := fs.String("danmaku-overlap", "", "弹幕防重叠策略：smart|overlap")
		if err := fs.Parse(args[1:]); err != nil {
			return NewErrorEnvelope("config set", ExitUsage, "INVALID_ARGS", err.Error(), "", nil)
		}
		var updates [][2]string
		if *folder != "" {
			updates = append(updates, [2]string{"download_folder", *folder})
		}
		ffmpegSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "ffmpeg" {
				ffmpegSet = true
			}
		})
		if ffmpegSet {
			v := strings.TrimSpace(*ffmpegPath)
			if strings.EqualFold(v, "clear") || strings.EqualFold(v, "empty") {
				v = ""
			}
			updates = append(updates, [2]string{"ffmpeg_path", v})
		}
		if *concurrent > 0 {
			updates = append(updates, [2]string{"max_concurrent_downloads", strconv.Itoa(*concurrent)})
		}
		if *tier != "" {
			tierMap := map[string]string{"normal": "1", "fast": "4", "ultra": "8", "max": "16"}
			val, ok := tierMap[strings.ToLower(*tier)]
			if !ok {
				return NewErrorEnvelope("config set", ExitUsage, "INVALID_TIER", "无效档位（可选 normal|fast|ultra|max）", "", nil)
			}
			updates = append(updates, [2]string{"download_threads", val})
		} else if *threads > 0 {
			updates = append(updates, [2]string{"download_threads", strconv.Itoa(*threads)})
		}
		if *dmOpacity != "" {
			updates = append(updates, [2]string{"danmaku_opacity", *dmOpacity})
		}
		if *dmArea != "" {
			updates = append(updates, [2]string{"danmaku_area", *dmArea})
		}
		if *dmScale != "" {
			updates = append(updates, [2]string{"danmaku_font_scale", *dmScale})
		}
		if *dmOverlap != "" {
			updates = append(updates, [2]string{"danmaku_overlap", *dmOverlap})
		}
		if len(updates) == 0 {
			return NewErrorEnvelope("config set", ExitUsage, "INVALID_ARGS", "请至少指定一个配置项", "", nil)
		}
		api, err := r.client.DoJSON(ctx, "POST", "/api/saveFields", nil, updates, nil)
		if err != nil {
			return mapErr("config set", err)
		}
		if !api.Success {
			return NewErrorEnvelope("config set", ExitError, "CONFIG_SAVE_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("config set", map[string]any{"message": api.Message, "updated": updates})
	}
	return NewErrorEnvelope("config", ExitUsage, "UNKNOWN_SUBCOMMAND", "用法：kdown config get | set [选项]", "", nil)
}

func (r *Runner) cmdStartup(ctx context.Context, args []string) Envelope {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		var st map[string]any
		api, err := r.client.DoJSON(ctx, "GET", "/api/getStartup", nil, nil, &st)
		if err != nil {
			return mapErr("startup status", err)
		}
		if !api.Success {
			return NewErrorEnvelope("startup status", ExitError, "STARTUP_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("startup status", st)
	case "enable", "disable":
		var tail []string
		if len(args) > 1 {
			tail = args[1:]
		}
		subArgs, yesFlag := extractYesFlag(tail)
		if len(subArgs) > 0 {
			return NewErrorEnvelope("startup "+sub, ExitUsage, "INVALID_ARGS", "用法：kdown startup enable|disable --yes", "", nil)
		}
		if !r.global.Yes && !yesFlag {
			return NewErrorEnvelope("startup "+sub, ExitAuthOrConfirm, "CONFIRMATION_REQUIRED", "修改系统登录后自启需要显式确认", "请附加 --yes 执行", nil)
		}
		var st map[string]any
		api, err := r.client.DoJSON(ctx, "POST", "/api/setStartup", nil, map[string]bool{"enabled": sub == "enable"}, &st)
		if err != nil {
			return mapErr("startup "+sub, err)
		}
		if !api.Success {
			return NewErrorEnvelope("startup "+sub, ExitError, "STARTUP_FAILED", api.Message, "", nil)
		}
		return NewOKEnvelope("startup "+sub, st)
	default:
		return NewErrorEnvelope("startup", ExitUsage, "UNKNOWN_SUBCOMMAND", "用法：kdown startup status|enable|disable", "", nil)
	}
}

type scannedLine struct {
	text string
	err  error
}

func startLineReader(r io.Reader) <-chan scannedLine {
	ch := make(chan scannedLine, 1)
	go func() {
		defer close(ch)
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			ch <- scannedLine{text: scanner.Text()}
		}
		if err := scanner.Err(); err != nil {
			ch <- scannedLine{err: err}
		}
	}()
	return ch
}

func (r *Runner) cmdSession(ctx context.Context) Envelope {
	r.inSession = true
	defer func() { r.inSession = false }()
	lineCh := startLineReader(r.env.Stdin)
	handled := 0
	for {
		select {
		case <-ctx.Done():
			return mapErr("session", ctx.Err())
		case sl, ok := <-lineCh:
			if !ok {
				return NewOKEnvelope("session", map[string]any{"eof": true, "handled": handled})
			}
			if sl.err != nil {
				return mapErr("session", sl.err)
			}
			line := strings.TrimSpace(sl.text)
			if line == "" {
				continue
			}
			var req struct {
				ID      any      `json:"id"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
			}
			if err := json.Unmarshal([]byte(line), &req); err != nil || strings.TrimSpace(req.Command) == "" {
				e := NewErrorEnvelope("session", ExitUsage, "INVALID_REQUEST", "无效的 JSONL 会话请求（需要包含 command 字段）", "", nil)
				e.ID = req.ID
				_ = WriteEnvelope(r.env.Stdout, e, false)
				continue
			}
			cmdTrim := strings.TrimSpace(req.Command)
			if cmdTrim == "quit" || cmdTrim == "exit" {
				e := NewOKEnvelope("session", map[string]any{"closed": true, "handled": handled})
				e.ID = req.ID
				_ = WriteEnvelope(r.env.Stdout, e, false)
				return NewOKEnvelope("session", map[string]any{"closed": true, "handled": handled})
			}
			rawArgs := append(strings.Fields(cmdTrim), req.Args...)
			prevYes := r.global.Yes
			filteredArgs, yesFlag := extractYesFlag(rawArgs)
			r.global.Yes = prevYes || yesFlag
			reqCtx := ctx
			var reqCancel context.CancelFunc
			if r.global.Timeout > 0 {
				reqCtx, reqCancel = context.WithTimeout(ctx, r.global.Timeout)
			}
			resp := r.dispatch(reqCtx, filteredArgs)
			if reqCancel != nil {
				reqCancel()
			}
			r.global.Yes = prevYes
			resp.ID = req.ID
			_ = WriteEnvelope(r.env.Stdout, resp, false)
			handled++
		}
	}
}

func readPromptLine(ctx context.Context, lineCh <-chan scannedLine) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case sl, ok := <-lineCh:
		if !ok {
			return "", io.EOF
		}
		if sl.err != nil {
			return "", sl.err
		}
		return strings.TrimSpace(sl.text), nil
	}
}

func (r *Runner) runInteractiveDownloadWizard(ctx context.Context, lineCh <-chan scannedLine) Envelope {
	prompt := func(msg string) (string, error) {
		fmt.Fprint(r.env.Stderr, msg)
		return readPromptLine(ctx, lineCh)
	}
	inp, err := prompt("输入链接或 BV/EP/SS 号（留空取消）> ")
	if err != nil {
		if errors.Is(err, io.EOF) {
			return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
		}
		return mapErr("interactive download", err)
	}
	if inp == "" || strings.EqualFold(inp, "c") {
		fmt.Fprintln(r.env.Stderr, "已取消。")
		return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
	}
	grp, err := r.resolveInput(ctx, inp, "", "")
	if err != nil {
		return mapErr("interactive download", err)
	}
	fmt.Fprintf(r.env.Stderr, "\n标题：%s（UP：%s，共 %d 集）\n", grp.Title, grp.Owner, len(grp.Entries))
	for _, e := range grp.Entries {
		fmt.Fprintf(r.env.Stderr, "  [%d] %s（%ds）\n", e.Page, e.Title, e.Duration)
	}
	epSpec := "1"
	if len(grp.Entries) > 1 {
		ans, perr := prompt("选择分集（例如 1、1,3-5、all，默认 1，c 取消）> ")
		if perr != nil {
			if errors.Is(perr, io.EOF) {
				return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
			}
			return mapErr("interactive download", perr)
		}
		if strings.EqualFold(ans, "c") {
			fmt.Fprintln(r.env.Stderr, "已取消。")
			return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
		}
		if ans != "" {
			epSpec = ans
		}
	}
	selectedEntries, err := filterEntries(grp.Entries, epSpec)
	if err != nil {
		return mapErr("interactive download", err)
	}
	pi, err := r.fetchPlayInfo(ctx, selectedEntries[0])
	if err != nil {
		return mapErr("interactive download", err)
	}
	cat := BuildStreamCatalog(pi)
	if len(cat.Videos) == 0 && len(cat.Audios) == 0 {
		return NewErrorEnvelope("interactive download", ExitError, "NO_STREAMS_AVAILABLE", "未探测到可用的视频或音频流", "", nil)
	}
	if len(cat.Badges) > 0 {
		fmt.Fprintf(r.env.Stderr, "规格标签：%s\n", strings.Join(cat.Badges, " · "))
	}
	if len(cat.Videos) > 0 {
		fmt.Fprintln(r.env.Stderr, "\n可用视频流：")
		for i, v := range cat.Videos {
			fmt.Fprintf(r.env.Stderr, "  [%d] %s (%d) %dx%d %sfps %s %dkbps\n",
				i+1, v.Label, v.Quality, v.Width, v.Height, v.FrameRate, v.Codec, v.Bandwidth/1000)
		}
	}
	if len(cat.Audios) > 0 {
		fmt.Fprintln(r.env.Stderr, "\n可用音轨：")
		for i, a := range cat.Audios {
			fmt.Fprintf(r.env.Stderr, "  [%d] %s (ID=%d, %s) %dkbps [%s]\n",
				i+1, a.Label, a.ID, a.Codec, a.Bandwidth/1000, a.Key)
		}
	}
	if len(cat.Subtitles) > 0 {
		var langs []string
		for _, s := range cat.Subtitles {
			langs = append(langs, s.Label+"("+s.Language+")")
		}
		fmt.Fprintf(r.env.Stderr, "可用字幕：%s\n", strings.Join(langs, ", "))
	} else {
		fmt.Fprintf(r.env.Stderr, "字幕状态：%s\n", cat.SubtitleStatus)
	}

	dlType, err := prompt("\n下载类型 [merge/video/audio，默认 merge，c 取消] > ")
	if err != nil {
		if errors.Is(err, io.EOF) {
			return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
		}
		return mapErr("interactive download", err)
	}
	if strings.EqualFold(dlType, "c") {
		fmt.Fprintln(r.env.Stderr, "已取消。")
		return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
	}
	dlType = strings.ToLower(dlType)
	if dlType == "" {
		dlType = "merge"
	}
	if dlType != "merge" && dlType != "video" && dlType != "audio" {
		return NewErrorEnvelope("interactive download", ExitUsage, "INVALID_ARGS", "无效的下载类型", "", nil)
	}

	wantQ, wantCodec := 0, ""
	if dlType != "audio" && len(cat.Videos) > 0 {
		vAns, verr := prompt("选择视频流序号（默认 1）> ")
		if verr != nil {
			if errors.Is(verr, io.EOF) {
				return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
			}
			return mapErr("interactive download", verr)
		}
		vIdx := 1
		if vAns != "" {
			vIdx, err = strconv.Atoi(vAns)
			if err != nil || vIdx < 1 || vIdx > len(cat.Videos) {
				return NewErrorEnvelope("interactive download", ExitUsage, "INVALID_ARGS", "无效的视频流序号", "", nil)
			}
		}
		wantQ = cat.Videos[vIdx-1].Quality
		wantCodec = cat.Videos[vIdx-1].Codec
	}

	audioPref := ""
	if dlType != "video" && len(cat.Audios) > 0 {
		aAns, aerr := prompt("选择音轨序号（默认 1）> ")
		if aerr != nil {
			if errors.Is(aerr, io.EOF) {
				return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
			}
			return mapErr("interactive download", aerr)
		}
		aIdx := 1
		if aAns != "" {
			aIdx, err = strconv.Atoi(aAns)
			if err != nil || aIdx < 1 || aIdx > len(cat.Audios) {
				return NewErrorEnvelope("interactive download", ExitUsage, "INVALID_ARGS", "无效的音轨序号", "", nil)
			}
		}
		audioPref = cat.Audios[aIdx-1].Key
	}

	container, err := prompt("输出容器 [auto/mp4/mkv，默认 auto] > ")
	if err != nil {
		if errors.Is(err, io.EOF) {
			return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
		}
		return mapErr("interactive download", err)
	}
	container = strings.ToLower(container)
	if container == "" {
		container = "auto"
	}
	if container != "auto" && container != "mp4" && container != "mkv" {
		return NewErrorEnvelope("interactive download", ExitUsage, "INVALID_ARGS", "无效的容器格式", "", nil)
	}

	incDanmaku := false
	if dlType != "audio" {
		dmAns, derr := prompt("是否包含弹幕？[y/N] > ")
		if derr != nil && !errors.Is(derr, io.EOF) {
			return mapErr("interactive download", derr)
		}
		incDanmaku = strings.EqualFold(dmAns, "y") || strings.EqualFold(dmAns, "yes")
	}

	folder := ""
	var fields map[string]string
	if api, ferr := r.client.DoJSON(ctx, "GET", "/api/getFields", nil, nil, &fields); ferr == nil && api.Success {
		folder = fields["download_folder"]
	}

	selOpt := SelectionOptions{
		DownloadType:   dlType,
		Quality:        wantQ,
		Codec:          wantCodec,
		AudioPref:      audioPref,
		Container:      container,
		IncludeDanmaku: incDanmaku,
		AllowFallback:  false,
	}
	var toCreate []task.TaskInDB
	fmt.Fprintln(r.env.Stderr, "\n=== 下载预览 ===")
	fmt.Fprintf(r.env.Stderr, "去向：%s\n", DestinationText(folder))
	for i, e := range selectedEntries {
		epi := pi
		if i > 0 {
			epi, err = r.fetchPlayInfo(ctx, e)
			if err != nil {
				return mapErr("interactive download", err)
			}
		}
		sel, serr := ResolveSelection(epi, selOpt)
		if serr != nil {
			return NewErrorEnvelope("interactive download", ExitError, "STREAM_UNAVAILABLE", serr.Error(), "", nil)
		}
		var vURL, aURL, vCodec, aCodec, vLabel, aLabel string
		var vBack, aBack []string
		var vBW, aBW, vW, vH, aID int
		var fmtID common.MediaFormat = 80
		if sel.Video != nil {
			vURL, vBack, vCodec, vLabel, vBW, vW, vH, fmtID = sel.Video.BaseURL, sel.Video.BackupURL, sel.Video.Codecs, sel.VideoLabel, sel.Video.Bandwidth, sel.Video.Width, sel.Video.Height, sel.Video.ID
		}
		if sel.Audio != nil {
			aURL, aBack, aID, aCodec, aLabel, aBW = sel.Audio.BaseURL, sel.Audio.BackupURL, int(sel.Audio.ID), sel.Audio.Codecs, sel.AudioLabel, sel.Audio.Bandwidth
		}
		title := e.Title
		if grp.Title != "" && grp.Title != e.Title && len(selectedEntries) > 1 {
			title = fmt.Sprintf("[%s] %s", grp.Title, e.Title)
		}
		item := task.TaskInDB{
			TaskInitOption: task.TaskInitOption{
				Bvid: e.Bvid, Cid: e.Cid, Epid: e.Epid, Format: fmtID,
				Title: title, Owner: e.Owner, Cover: e.Cover,
				Video: vURL, VideoBackupURLs: vBack, VideoCodec: vCodec, VideoLabel: vLabel, VideoBitrate: vBW, VideoWidth: vW, VideoHeight: vH,
				Audio: aURL, AudioBackupURLs: aBack, AudioID: aID, AudioCodec: aCodec, AudioLabel: aLabel, AudioBitrate: aBW,
				OutputExt: sel.OutputExt, StreamInfo: sel.StreamInfo, IncludeDanmaku: dlType != "audio" && incDanmaku,
				DeliveryMode:   "local",
				EstimatedBytes: sel.EstimatedSize, Duration: epi.Dash.Duration, DownloadType: dlType,
			},
		}
		toCreate = append(toCreate, item)
		fmt.Fprintf(r.env.Stderr, "  - %s | %s | 约 %.2f MiB\n", title, sel.StreamInfo, float64(sel.EstimatedSize)/(1024*1024))
	}

	confirm, err := prompt(fmt.Sprintf("确认创建以上 %d 项任务？[y/N] > ", len(toCreate)))
	if err != nil {
		if errors.Is(err, io.EOF) {
			fmt.Fprintln(r.env.Stderr, "已取消，未创建任何任务。")
			return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
		}
		return mapErr("interactive download", err)
	}
	if !strings.EqualFold(confirm, "y") && !strings.EqualFold(confirm, "yes") {
		fmt.Fprintln(r.env.Stderr, "已取消，未创建任何任务。")
		return NewOKEnvelope("interactive download", map[string]any{"canceled": true, "created": 0})
	}

	var createData map[string]any
	api, err := r.client.DoJSON(ctx, "POST", "/api/createTask", nil, toCreate, &createData)
	if err != nil {
		return mapErr("interactive download", err)
	}
	if !api.Success {
		return NewErrorEnvelope("interactive download", ExitError, "CREATE_TASK_FAILED", api.Message, "", createData)
	}
	var createReceipt struct {
		TaskIDs []int64 `json:"taskIds"`
	}
	if len(api.Data) > 0 && string(api.Data) != "null" {
		_ = json.Unmarshal(api.Data, &createReceipt)
	}
	fmt.Fprintf(r.env.Stderr, "已创建任务：%v，正在跟踪进度…\n", createReceipt.TaskIDs)
	if len(createReceipt.TaskIDs) == 0 {
		return NewOKEnvelope("interactive download", map[string]any{"created": len(toCreate), "create_result": createData})
	}
	waited, doneCount, errCount, cancelCount, err := r.waitForExactTaskIDs(ctx, createReceipt.TaskIDs)
	if err != nil {
		return mapErr("interactive download", err)
	}
	for _, t := range waited {
		fmt.Fprintf(r.env.Stderr, "  [#%d] %s → %s\n", t.ID, t.Title, t.Status)
	}
	data := map[string]any{
		"created":   len(toCreate),
		"task_ids":  createReceipt.TaskIDs,
		"succeeded": doneCount,
		"failed":    errCount,
		"canceled":  cancelCount,
		"tasks":     sanitizeTaskRows(waited),
	}
	if errCount > 0 {
		return newErrorWithData("interactive download", ExitError, "TASK_FAILED", fmt.Sprintf("有 %d 项任务失败", errCount), "", data)
	}
	if cancelCount > 0 {
		return newErrorWithData("interactive download", ExitCanceledOrTimeout, "TASK_CANCELED", fmt.Sprintf("有 %d 项任务已取消", cancelCount), "", data)
	}
	return NewOKEnvelope("interactive download", data)
}

func (r *Runner) cmdInteractive(ctx context.Context) Envelope {
	if !r.isInteractive() {
		return NewErrorEnvelope("interactive", ExitUsage, "NON_INTERACTIVE", "当前不是交互终端，无法进入引导菜单", "请直接运行子命令或 kdown session", nil)
	}
	fmt.Fprintln(r.env.Stderr, "=== kamiyadown CLI (kdown) 交互模式 ===")
	if err := r.ensureLoggedIn(ctx, "interactive"); err != nil {
		return mapErr("interactive", err)
	}
	lineCh := startLineReader(r.env.Stdin)
	for {
		fmt.Fprintln(r.env.Stderr, "\n[1] 下载视频（引导选集/规格/确认）  [2] 预览视频规格  [3] 查看任务队列  [4] 查看设置  [5] 进入 JSONL 会话  [0] 退出")
		fmt.Fprint(r.env.Stderr, "请选择操作 > ")
		line, err := readPromptLine(ctx, lineCh)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return NewOKEnvelope("interactive", map[string]any{"exit": "eof"})
			}
			return mapErr("interactive", err)
		}
		switch line {
		case "0", "q", "exit":
			return NewOKEnvelope("interactive", map[string]any{"exit": "user"})
		case "1":
			env := r.runInteractiveDownloadWizard(ctx, lineCh)
			_ = WriteEnvelope(r.env.Stderr, env, true)
		case "2":
			fmt.Fprint(r.env.Stderr, "输入链接或 BV/EP/SS 号 > ")
			inp, perr := readPromptLine(ctx, lineCh)
			if perr != nil {
				if errors.Is(perr, io.EOF) {
					return NewOKEnvelope("interactive", map[string]any{"exit": "eof"})
				}
				return mapErr("interactive", perr)
			}
			env := r.cmdInspect(ctx, []string{inp})
			_ = WriteEnvelope(r.env.Stderr, env, true)
		case "3":
			env := r.cmdQueue(ctx, []string{"list"})
			_ = WriteEnvelope(r.env.Stderr, env, true)
		case "4":
			env := r.cmdConfig(ctx, []string{"get"})
			_ = WriteEnvelope(r.env.Stderr, env, true)
		case "5":
			return r.cmdSession(ctx)
		default:
			fmt.Fprintln(r.env.Stderr, "无效选项，请输入 0-5。")
		}
	}
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
