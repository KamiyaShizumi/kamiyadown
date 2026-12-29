// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"kamiyadown/common"
	"kamiyadown/danmaku"
	"kamiyadown/router"
	"kamiyadown/service"
	"kamiyadown/startup"
	"kamiyadown/task"
	"kamiyadown/util"

	_ "modernc.org/sqlite"
)

const (
	HTTP_PORT = 8098
	HTTP_HOST = "127.0.0.1"
	VERSION   = common.VersionTag
	AUTHOR    = common.Author
)

var host = flag.String("host", HTTP_HOST, "本机服务监听地址，仅允许回环地址（127.0.0.1 / ::1 / localhost）")
var background = flag.Bool("background", false, "在后台启动，不打开浏览器")
var desktopParent = flag.Bool("desktop-parent", false, "由内嵌桌面窗口拥有，通过标准输入关闭时退出")
var headless = flag.Bool("headless", false, "不显示托盘，用于后台托管或本地验证")
var managedLocal = flag.Bool("managed-local", false, "由 CLI 按需拉起的受管本机回环后端")
var idleTimeout = flag.Duration("idle-timeout", 0, "受管本机后端空闲自动退出时间（0 表示不自动退出）")
var dataDir = flag.String("data-dir", "", "数据与日志目录（优先覆盖平台默认路径）")
var port = flag.Int("port", HTTP_PORT, "HTTP 服务端口")
var activePort = HTTP_PORT
var urlLocal string
var urlLocalUnix string
var listener net.Listener
var staticDir string
var exeDir string
var instanceLock *service.FileLock
var lockMetaPath string
var instanceToken string
var lockMetaOwned bool
var lockCleanupOnce sync.Once

func newInstanceToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

func releaseOwnedInstanceLock() {
	lockCleanupOnce.Do(func() {
		if lockMetaPath != "" && lockMetaOwned {
			if raw, err := os.ReadFile(lockMetaPath); err == nil {
				var meta struct {
					PID           int    `json:"pid"`
					InstanceToken string `json:"instanceToken"`
				}
				if json.Unmarshal(raw, &meta) == nil && meta.PID == os.Getpid() && meta.InstanceToken != "" && meta.InstanceToken == instanceToken {
					_ = os.Remove(lockMetaPath)
				}
			}
		}
		if instanceLock != nil {
			_ = instanceLock.Release()
		}
	})
}

func isLoopbackHost(h string) bool {
	trimmed := strings.Trim(strings.TrimSpace(h), "[]")
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func normalizeListenHost(h string) string {
	trimmed := strings.Trim(strings.TrimSpace(h), "[]")
	if strings.EqualFold(trimmed, "localhost") {
		return "127.0.0.1"
	}
	return trimmed
}

func formatBrowserURL(addr net.Addr, fallbackHost string, fallbackPort int) string {
	if tcp, ok := addr.(*net.TCPAddr); ok && tcp != nil {
		return "http://" + net.JoinHostPort(tcp.IP.String(), strconv.Itoa(tcp.Port))
	}
	return "http://" + net.JoinHostPort(fallbackHost, strconv.Itoa(fallbackPort))
}

func probeMatchingLocal(addr, expectedDataDirID string) bool {
	client := &http.Client{
		Timeout: 500 * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get("http://" + addr + "/api/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			OK              bool   `json:"ok"`
			App             string `json:"app"`
			Mode            string `json:"mode"`
			Version         string `json:"version"`
			ProtocolVersion int    `json:"protocolVersion"`
			DataDirID       string `json:"dataDirId"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return false
	}
	if !payload.Success || !payload.Data.OK {
		return false
	}
	if payload.Data.App != service.AppName || payload.Data.Mode != service.LocalMode || payload.Data.Version != common.VersionTag || payload.Data.ProtocolVersion != service.ProtocolVersion {
		return false
	}
	if strings.TrimSpace(payload.Data.DataDirID) == "" {
		return false
	}
	if expectedDataDirID != "" && payload.Data.DataDirID != expectedDataDirID {
		return false
	}
	return true
}

func writeLockMeta(path, host string, port int, managed bool, dataDirID, token string) error {
	if path == "" {
		return nil
	}
	payload := map[string]any{
		"pid":           os.Getpid(),
		"instanceToken": token,
		"app":           service.AppName,
		"mode":          service.LocalMode,
		"host":          host,
		"port":          port,
		"version":       common.VersionTag,
		"dataDirId":     dataDirID,
		"managed":       managed,
		"startedAt":     time.Now().UTC().Format(time.RFC3339),
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0600)
}

func readLockMetaAddr(dataDir string) (addr, browserURL string, ok bool) {
	if strings.TrimSpace(dataDir) == "" {
		return "", "", false
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "backend.lock.json"))
	if err != nil {
		return "", "", false
	}
	var meta struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil || meta.Port <= 0 || meta.Port > 65535 {
		return "", "", false
	}
	h := normalizeListenHost(meta.Host)
	if h == "" {
		h = "127.0.0.1"
	}
	addr = net.JoinHostPort(h, strconv.Itoa(meta.Port))
	return addr, "http://" + addr, true
}

func idleCheckInterval(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return 5 * time.Second
	}
	interval := timeout / 4
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
	return interval
}

func main() {
	os.Exit(run())
}

func run() int {
	flag.Parse()
	if *desktopParent { *headless = true; *background = true; *host = "127.0.0.1" }
	if !isLoopbackHost(*host) {
		log.Fatalf("拒绝监听非回环地址 %q：kamiyadown %s 仅支持本机回环（127.0.0.1 / ::1 / localhost）", *host, VERSION)
	}
	portExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			portExplicit = true
		}
	})
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	exeDir = filepath.Dir(executable)
	cfgDir, _ := os.UserConfigDir()
	homeDir, _ := os.UserHomeDir()
	resolved, err := service.ResolvePaths(service.PathEnv{
		GOOS:          runtime.GOOS,
		ExePath:       executable,
		UserConfigDir: cfgDir,
		UserHomeDir:   homeDir,
		FlagDataDir:   *dataDir,
	})
	if err != nil {
		log.Fatal(err)
	}
	if runtime.GOOS == "windows" || (!resolved.InMacAppBundle && runtime.GOOS != "linux") {
		if err := os.Chdir(exeDir); err != nil {
			log.Fatal(err)
		}
	}
	if err := os.MkdirAll(resolved.DataDir, 0755); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(resolved.LogDir, 0755); err != nil {
		log.Fatal(err)
	}
	staticDir = resolved.StaticDir
	util.SetDefaultDBPath(resolved.DBPath)
	util.SetDefaultDownloadFolder(resolved.DefaultDownloadDir)

	effPort, shouldPersistPort, perr := service.ResolveEffectivePort(*port, portExplicit, HTTP_PORT, resolved.ConfigPath)
	if perr != nil {
		log.Printf("服务端口配置警告：%v", perr)
	}
	if *desktopParent { effPort = 0; shouldPersistPort = false; perr = nil }
	activePort = effPort

	inheritedDataDir := ""
	if resolved.ExplicitDataDir || runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		inheritedDataDir = resolved.DataDir
	}
	startup.SetLaunchOptions(startup.LaunchOptions{
		Port:     activePort,
		DataDir:  inheritedDataDir,
		Headless: *headless,
	})

	if rl, lerr := service.NewRollingLogger(filepath.Join(resolved.LogDir, "kamiyadown-service.log"), service.DefaultLogMaxBytes, service.DefaultLogMaxBackups); lerr == nil {
		service.SetRollingLogger(rl)
		log.SetOutput(io.MultiWriter(os.Stderr, rl))
	}
	router.SetManagedMode(*managedLocal)
	activeDataDirID := service.SetDataDirID(resolved.DataDir)
	listenHost := normalizeListenHost(*host)
	urlLocal = "http://" + net.JoinHostPort(listenHost, strconv.Itoa(activePort))
	urlLocalUnix = fmt.Sprintf("%s?___%d", urlLocal, time.Now().UnixMilli())
	bindAddr := net.JoinHostPort(listenHost, strconv.Itoa(activePort))

	// Acquire per-DataDir mutex before binding or touching SQLite. Fail closed on error.
	lockPath := filepath.Join(resolved.DataDir, "service.mutex")
	fl, acquired, lerr := service.TryAcquireFileLock(lockPath)
	if lerr != nil {
		log.Printf("致命错误：无法创建实例锁 %s：%v", lockPath, lerr)
		if !*background && !*headless {
			util.ShowStartupError(fmt.Sprintf("无法创建实例锁（%s）：%v", lockPath, lerr))
		}
		return 1
	} else if !acquired {
		probeAddr := bindAddr
		openURL := urlLocalUnix
		if metaAddr, metaURL, ok := readLockMetaAddr(resolved.DataDir); ok {
			probeAddr = metaAddr
			openURL = fmt.Sprintf("%s?___%d", metaURL, time.Now().UnixMilli())
		}
		if probeMatchingLocal(probeAddr, activeDataDirID) {
			if !*background && !*headless {
				openBrowser(openURL)
			}
			return 0
		}
		log.Printf("已有另一个 kamiyadown 实例占用数据目录 %s", resolved.DataDir)
		if !*background && !*headless {
			util.ShowStartupError(fmt.Sprintf("已有另一个 kamiyadown 实例正在运行（数据目录：%s）。", resolved.DataDir))
		}
		return 1
	} else {
		instanceLock = fl
		instanceToken = newInstanceToken()
		router.SetShutdownHook(releaseOwnedInstanceLock)
		defer releaseOwnedInstanceLock()
	}

	// Reserve the loopback port before touching SQLite.
	listener, err = net.Listen("tcp", bindAddr)
	if err != nil {
		log.Printf("无法监听 %s：%v", bindAddr, err)
		if probeMatchingLocal(bindAddr, activeDataDirID) {
			if !*background && !*headless {
				openBrowser(urlLocalUnix)
			}
			return 0
		}
		if !*background && !*headless {
			util.ShowStartupError(fmt.Sprintf("无法使用端口 %d。请先退出占用该端口的程序，或使用 --port 指定其他端口。", activePort))
		}
		return 1
	}
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok && tcpAddr != nil {
		activePort = tcpAddr.Port
		listenHost = tcpAddr.IP.String()
	}
	urlLocal = formatBrowserURL(listener.Addr(), listenHost, activePort)
	urlLocalUnix = fmt.Sprintf("%s?___%d", urlLocal, time.Now().UnixMilli())

	if shouldPersistPort {
		if serr := service.SaveServiceConfig(resolved.ConfigPath, service.ServiceConfig{Port: activePort}); serr != nil {
			log.Printf("保存服务端口配置失败：%v", serr)
		}
	}
	if resolved.LegacyDBPath != "" {
		mres, merr := service.MigrateLegacyDataIfSafe(resolved.LegacyDBPath, resolved.DBPath)
		if merr != nil {
			log.Printf("旧数据迁移检查失败（action=%s）：%v", mres.Action, merr)
		} else if mres.Action != "none" {
			log.Printf("旧数据迁移检查（action=%s）：%s", mres.Action, mres.Reason)
		}
	}

	mustInitTables()
	if ledger, lerr := service.InitTempArtifactLedger(resolved.DataDir, activeDataDirID, instanceToken); lerr != nil {
		log.Printf("temp artifact ledger degraded (fail-closed, original temp-artifacts.json preserved; downloads continue safely): %v", lerr)
	} else if sum, ierr := ledger.InspectOrphans(); ierr != nil {
		log.Printf("temp artifact orphan inspect warning: %v", ierr)
	} else {
		service.SetRecoveryOrphanSummary(sum.Count, sum.TotalBytes)
		if sum.Count > 0 {
			log.Printf("recovery orphan temp artifacts detected (read-only report, preserved for manual review): count=%d bytes=%d skipped=%d", sum.Count, sum.TotalBytes, sum.SkippedCount)
		}
	}
	lockMetaPath = filepath.Join(resolved.DataDir, "backend.lock.json")
	if werr := writeLockMeta(lockMetaPath, listenHost, activePort, *managedLocal, activeDataDirID, instanceToken); werr != nil {
		log.Printf("写入实例元数据失败：%v", werr)
	} else {
		lockMetaOwned = true
	}
	if _, ferr := util.GetFFmpegPath(); ferr != nil {
		log.Printf("FFmpeg 提示：%v", ferr)
	}
	if *headless {
		mustRunServer()
		done := make(chan struct{})
		idleExit := make(chan struct{})
		if *managedLocal && *idleTimeout > 0 {
			go func() {
				ticker := time.NewTicker(idleCheckInterval(*idleTimeout))
				defer ticker.Stop()
				for {
					select {
					case <-done:
						return
					case <-ticker.C:
						if task.ActiveCount() == 0 && time.Since(service.LastActivity()) >= *idleTimeout {
							log.Printf("受管本机后端空闲已达 %s，正在优雅退出", *idleTimeout)
							close(idleExit)
							return
						}
					}
				}
			}()
		}
		parentClosed := make(chan struct{})
		if *desktopParent { go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(parentClosed) }() }
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		select {
		case <-sig:
		case <-idleExit:
		case <-parentClosed:
		}
		close(done)
		router.StopApplication()
		return 0
	}
	runTray()
	return 0
}

func mustRunServer() {
	http.Handle("/", http.FileServer(http.Dir(staticDir)))
	http.Handle("/api/", router.ProtectAPI(http.StripPrefix("/api", router.API())))
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	router.SetMainServer(server)
	go func() {
		err := server.Serve(listener)
		if err != nil && err != http.ErrServerClosed {
			log.Fatal("http.ListenAndServe:", err)
		}
	}()
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		log.Printf("openBrowser: %v.", errors.New("unsupported operating system"))
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("openBrowser: %v.", err)
	}
	fmt.Printf("Opened in default browser: %s.\n", url)
}

func mustReadFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalln("os.ReadFile:", err)
	}
	return data
}

func mustInitTables() {
	db := util.MustGetDB()

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS "field" (
		"name" TEXT PRIMARY KEY NOT NULL,
		"value" TEXT
	)`); err != nil {
		log.Fatalln("create table field:", err)
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS "log" (
		"id" integer NOT NULL PRIMARY KEY AUTOINCREMENT,
		"content" TEXT NOT NULL,
		"create_at" text NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		log.Fatalln("create table log:", err)
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS "task" (
		"id" integer NOT NULL PRIMARY KEY AUTOINCREMENT,
		"bvid" text NOT NULL,
		"cid" integer NOT NULL,
		"format" integer NOT NULL,
		"title" text NOT NULL,
		"owner" text NOT NULL,
		"cover" text NOT NULL,
		"status" text NOT NULL,
		"folder" text NOT NULL,
		"duration" integer NOT NULL,
		"download_type" text NOT NULL DEFAULT 'merge',
		"output_ext" text NOT NULL DEFAULT '',
		"stream_info" text NOT NULL DEFAULT '',
		"error_message" text NOT NULL DEFAULT '',
		"include_danmaku" integer NOT NULL DEFAULT 0,
		"danmaku_status" text NOT NULL DEFAULT '',
		"danmaku_count" integer NOT NULL DEFAULT 0,
		"video_width" integer NOT NULL DEFAULT 0,
		"video_height" integer NOT NULL DEFAULT 0,
		"epid" integer NOT NULL DEFAULT 0,
		"video_codec" text NOT NULL DEFAULT '',
		"audio_codec" text NOT NULL DEFAULT '',
		"retry_of" integer NOT NULL DEFAULT 0,
		"delivery_mode" text NOT NULL DEFAULT '',
		"stage_status" text NOT NULL DEFAULT '',
		"stage_expires_at" text NOT NULL DEFAULT '',
		"stage_bytes" integer NOT NULL DEFAULT 0,
		"owner_session" text NOT NULL DEFAULT '',
		"stage_space_status" text NOT NULL DEFAULT '',
		"stage_size_basis" text NOT NULL DEFAULT '',
		"stage_required_bytes" integer NOT NULL DEFAULT 0,
		"queue_priority" integer NOT NULL DEFAULT 0,
		"multi_track_json" text NOT NULL DEFAULT '',
		"audio_id" integer NOT NULL DEFAULT 0,
		"direct_buffer_tier" text NOT NULL DEFAULT '',
		"create_at" text NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		log.Fatalln("create table task:", err)
	}

	if _, err := util.GetCurrentFolder(db); err != nil {
		log.Fatalln("util.GetCurrentFolder:", err)
	}

	if err := addMissingColumns(db); err != nil {
		log.Fatalln("addMissingColumns:", err)
	}

	if rep, err := service.RecoverPersistedTasks(db, time.Now().UTC()); err != nil {
		log.Printf("recovery warning: %v", err)
	} else if rep.LegacyLANCount+rep.InterruptedLocalCount > 0 {
		log.Printf("service recovery: legacyLan=%d interruptedLocal=%d", rep.LegacyLANCount, rep.InterruptedLocalCount)
	}

	if fields, err := util.GetFields(db, "max_concurrent_downloads", "download_threads", "danmaku_opacity", "danmaku_area", "danmaku_font_scale", "danmaku_overlap", "ffmpeg_path"); err == nil {
		if v, convErr := strconv.Atoi(fields["max_concurrent_downloads"]); convErr == nil && v >= 1 {
			task.SetMaxConcurrentDownloads(v)
		}
		if v, convErr := strconv.Atoi(fields["download_threads"]); convErr == nil && v >= 1 {
			task.SetDownloadThreads(v)
		}
		if fp := strings.TrimSpace(fields["ffmpeg_path"]); fp != "" {
			util.SetConfiguredFFmpegPath(fp)
		}
		danmaku.SetStyleConfig(danmaku.ParseStyleFields(fields))
	}
}

func addMissingColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(task)`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var id, notNull, primaryKey int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&id, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	migrations := []struct {
		col string
		sql string
	}{
		{"download_type", `ALTER TABLE task ADD COLUMN download_type TEXT DEFAULT 'merge'`},
		{"output_ext", `ALTER TABLE task ADD COLUMN output_ext TEXT DEFAULT ''`},
		{"stream_info", `ALTER TABLE task ADD COLUMN stream_info TEXT DEFAULT ''`},
		{"error_message", `ALTER TABLE task ADD COLUMN error_message TEXT DEFAULT ''`},
		{"include_danmaku", `ALTER TABLE task ADD COLUMN include_danmaku INTEGER NOT NULL DEFAULT 0`},
		{"danmaku_status", `ALTER TABLE task ADD COLUMN danmaku_status TEXT NOT NULL DEFAULT ''`},
		{"danmaku_count", `ALTER TABLE task ADD COLUMN danmaku_count INTEGER NOT NULL DEFAULT 0`},
		{"video_width", `ALTER TABLE task ADD COLUMN video_width INTEGER NOT NULL DEFAULT 0`},
		{"video_height", `ALTER TABLE task ADD COLUMN video_height INTEGER NOT NULL DEFAULT 0`},
		{"epid", `ALTER TABLE task ADD COLUMN epid INTEGER NOT NULL DEFAULT 0`},
		{"video_codec", `ALTER TABLE task ADD COLUMN video_codec TEXT NOT NULL DEFAULT ''`},
		{"audio_codec", `ALTER TABLE task ADD COLUMN audio_codec TEXT NOT NULL DEFAULT ''`},
		{"retry_of", `ALTER TABLE task ADD COLUMN retry_of INTEGER NOT NULL DEFAULT 0`},
		{"delivery_mode", `ALTER TABLE task ADD COLUMN delivery_mode TEXT NOT NULL DEFAULT ''`},
		{"stage_status", `ALTER TABLE task ADD COLUMN stage_status TEXT NOT NULL DEFAULT ''`},
		{"stage_expires_at", `ALTER TABLE task ADD COLUMN stage_expires_at TEXT NOT NULL DEFAULT ''`},
		{"stage_bytes", `ALTER TABLE task ADD COLUMN stage_bytes INTEGER NOT NULL DEFAULT 0`},
		{"owner_session", `ALTER TABLE task ADD COLUMN owner_session TEXT NOT NULL DEFAULT ''`},
		{"stage_space_status", `ALTER TABLE task ADD COLUMN stage_space_status TEXT NOT NULL DEFAULT ''`},
		{"stage_size_basis", `ALTER TABLE task ADD COLUMN stage_size_basis TEXT NOT NULL DEFAULT ''`},
		{"stage_required_bytes", `ALTER TABLE task ADD COLUMN stage_required_bytes INTEGER NOT NULL DEFAULT 0`},
		{"queue_priority", `ALTER TABLE task ADD COLUMN queue_priority INTEGER NOT NULL DEFAULT 0`},
		{"multi_track_json", `ALTER TABLE task ADD COLUMN multi_track_json TEXT NOT NULL DEFAULT ''`},
		{"audio_id", `ALTER TABLE task ADD COLUMN audio_id INTEGER NOT NULL DEFAULT 0`},
		{"direct_buffer_tier", `ALTER TABLE task ADD COLUMN direct_buffer_tier TEXT NOT NULL DEFAULT ''`},
	}
	for _, m := range migrations {
		if !cols[m.col] {
			if _, err := db.Exec(m.sql); err != nil {
				return err
			}
		}
	}
	_, err = db.Exec(`UPDATE task SET download_type = 'merge' WHERE download_type IS NULL`)
	return err
}

func initHistoryTask(db *sql.DB) error {
	_, err := db.Exec(`UPDATE "task" SET "status" = 'error' WHERE "status" IN ('waiting', 'running')`)
	return err
}
