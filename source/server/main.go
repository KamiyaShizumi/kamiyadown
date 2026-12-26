// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package main

import (
	"database/sql"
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
	"syscall"
	"time"

	"kamiyadown/danmaku"
	"kamiyadown/lan"
	"kamiyadown/router"
	"kamiyadown/service"
	"kamiyadown/startup"
	"kamiyadown/task"
	"kamiyadown/util"

	_ "modernc.org/sqlite"
)

const (
	HTTP_PORT = 8098           // 限定 HTTP 服务器端口
	HTTP_HOST = ""             // 限定 HTTP 服务器主机
	VERSION   = "v2.3.0"       // 软件版本号，将影响托盘标题显示
	AUTHOR    = "KamiyaShizumi" // 软件署名
)

var host = flag.String("host", "127.0.0.1", "本机管理接口监听地址，默认仅回环 127.0.0.1（跨设备访问请在设置中开启受限局域网托管）")
var background = flag.Bool("background", false, "在后台启动，不打开浏览器")
var headless = flag.Bool("headless", false, "不显示托盘，用于后台托管或本地验证")
var dataDir = flag.String("data-dir", "", "数据与日志目录（优先覆盖平台默认路径；macOS 默认位于 Application Support/Logs）")
var allowLoopbackMedia = flag.Bool("allow-loopback-media", false, "仅用于隔离合成测试：允许 LAN 工作台拉取本机回环测试媒体")
var port = flag.Int("port", HTTP_PORT, "HTTP 服务端口")
var activePort = HTTP_PORT
var urlLocal string
var urlLocalUnix string
var listener net.Listener
var staticDir string
var exeDir string

func main() {
	flag.Parse()
	portExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			portExplicit = true
		}
	})
	// Windows logon starts apps from a different directory. Resolve all assets
	// and writable paths consistently before doing any work.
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
	if runtime.GOOS == "windows" || !resolved.InMacAppBundle {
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
	activePort = effPort

	inheritedDataDir := ""
	if resolved.ExplicitDataDir || runtime.GOOS == "darwin" {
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
	lan.SetAllowLoopbackMedia(*allowLoopbackMedia)
	applyTestFreeSpaceOverride()
	urlLocal = fmt.Sprintf("http://127.0.0.1:%d", activePort)
	urlLocalUnix = fmt.Sprintf("%s?___%d", urlLocal, time.Now().UnixMilli())
	// Reserve the port before touching SQLite. A second launch must never
	// reset the first instance's active tasks.
	listener, err = net.Listen("tcp", net.JoinHostPort(*host, strconv.Itoa(activePort)))
	if err != nil {
		log.Printf("无法监听端口 %d：%v", activePort, err)
		if !*background && !*headless {
			util.ShowStartupError(fmt.Sprintf("无法使用端口 %d。请先从托盘退出已运行的 kamiyadown，再打开当前版本。\n\n也可以使用 --port 参数指定其他端口。", activePort))
		}
		return
	}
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
	checkFFmpeg()
	if *headless {
		mustInitTables()
		mustRunServer()
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		router.StopApplication()
		return
	}
	// 启动托盘或无 CGO 后台守护
	runTray()
}

// checkFFmpeg 检测 ffmpeg 的安装情况，如果未安装则打印提示信息。
func checkFFmpeg() {
	if _, err := util.GetFFmpegPath(); err != nil {
		message := "未找到 FFmpeg。请确认 bin 文件夹内包含 ffmpeg.exe，然后重新打开 kamiyadown。"
		log.Print(message)
		if !*background && !*headless {
			util.ShowStartupError(message)
		}
		os.Exit(1)
	}
}

// 配置和启动 HTTP 服务器
func mustRunServer() {
	// 前端打包文件
	http.Handle("/", http.FileServer(http.Dir(staticDir)))
	// 后端接口服务
	http.Handle("/api/", router.ProtectAPI(http.StripPrefix("/api", router.API())))
	// 启动 HTTP 服务器
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	router.SetMainServer(server)
	go func() {
		err := server.Serve(listener)
		if err != nil && err != http.ErrServerClosed {
			log.Fatal("http.ListenAndServe:", err)
		}
	}()
}

// openBrowser 调用系统默认浏览器打开指定 URL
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
	}
	if err := cmd.Start(); err != nil {
		log.Printf("openBrowser: %v.", err)
	}
	fmt.Printf("Opened in default browser: %s.\n", url)
}

// mustReadFile 返回文件字节内容
func mustReadFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalln("os.ReadFile:", err)
	}
	return data
}


// mustInitTables 初始化数据表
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

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS "lan_session" (
		"id" TEXT PRIMARY KEY NOT NULL,
		"token_hash" TEXT NOT NULL,
		"csrf_token" TEXT NOT NULL,
		"remote_ip" TEXT NOT NULL,
		"label" TEXT NOT NULL DEFAULT '',
		"expires_at" TEXT NOT NULL,
		"created_at" TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"last_seen" TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		log.Fatalln("create table lan_session:", err)
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS "lan_claim" (
		"code" TEXT PRIMARY KEY NOT NULL,
		"task_id" INTEGER NOT NULL,
		"mode" TEXT NOT NULL,
		"status" TEXT NOT NULL DEFAULT 'active',
		"expires_at" TEXT NOT NULL,
		"created_at" TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"confirmed_at" TEXT NOT NULL DEFAULT '',
		"last_error" TEXT NOT NULL DEFAULT '',
		"transferred_bytes" INTEGER NOT NULL DEFAULT 0,
		"total_bytes" INTEGER NOT NULL DEFAULT 0,
		"resumable" INTEGER NOT NULL DEFAULT 0,
		"download_token" TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		log.Fatalln("create table lan_claim:", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS "lan_task_recovery" (
		"task_id" INTEGER PRIMARY KEY NOT NULL,
		"token_hash" TEXT NOT NULL DEFAULT '',
		"hint" TEXT NOT NULL DEFAULT '',
		"created_at" TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
		"last_used_at" TEXT NOT NULL DEFAULT '',
		"revoked_at" TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		log.Fatalln("create table lan_task_recovery:", err)
	}
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_lan_claim_task_id ON lan_claim(task_id)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_lan_claim_status_expires ON lan_claim(status, expires_at)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_delivery_stage ON task(delivery_mode, stage_status)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_owner_session ON task(owner_session, id DESC)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_lan_task_recovery_hash ON lan_task_recovery(token_hash)`)

	if _, err := util.GetCurrentFolder(db); err != nil {
		log.Fatalln("util.GetCurrentFolder:", err)
	}

	// 添加可能缺失的列（用于数据库迁移）
	if err := addMissingColumns(db); err != nil {
		log.Fatalln("addMissingColumns:", err)
	}

	if rep, err := service.RecoverPersistedTasks(db, time.Now().UTC()); err != nil {
		log.Printf("recovery warning: %v", err)
	} else if rep.ReadyStagedCount+rep.ExpiredStagedCount+rep.InterruptedStagedCount+rep.InterruptedDirectCount+rep.InterruptedLocalCount > 0 {
		log.Printf("service recovery: readyStaged=%d expiredStaged=%d interruptedStaged=%d interruptedDirect=%d interruptedLocal=%d",
			rep.ReadyStagedCount, rep.ExpiredStagedCount, rep.InterruptedStagedCount, rep.InterruptedDirectCount, rep.InterruptedLocalCount)
	}

	// 加载并发与弹幕样式设置
	if fields, err := util.GetFields(db, "max_concurrent_downloads", "download_threads", "danmaku_opacity", "danmaku_area", "danmaku_font_scale", "danmaku_overlap"); err == nil {
		if v, convErr := strconv.Atoi(fields["max_concurrent_downloads"]); convErr == nil && v >= 1 {
			task.SetMaxConcurrentDownloads(v)
		}
		if v, convErr := strconv.Atoi(fields["download_threads"]); convErr == nil && v >= 1 {
			task.SetDownloadThreads(v)
		}
		danmaku.SetStyleConfig(danmaku.ParseStyleFields(fields))
	}
	lan.GlobalManager.SetWorkbenchHandlers(router.LANWorkbenchAPI(), staticDir)
	if err := lan.GlobalManager.InitFromDB(db, activePort); err != nil {
		log.Printf("LAN manager init warning: %v", err)
	}
}

// addMissingColumns 添加可能缺失的列（用于数据库迁移）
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

// initHistoryTask 将上一次程序运行时未完成的任务进度全部变为 error
func initHistoryTask(db *sql.DB) error {
	_, _ = db.Exec(`UPDATE "task" SET "status" = 'error', "stage_status" = 'interrupted' WHERE "delivery_mode" = 'direct' AND "status" IN ('waiting', 'running')`)
	_, _ = db.Exec(`UPDATE "task" SET "status" = 'error', "stage_status" = 'error' WHERE "delivery_mode" = 'staged' AND "status" IN ('waiting', 'running')`)
	_, err := db.Exec(`UPDATE "task" SET "status" = 'error' WHERE "status" IN ('waiting', 'running')`)
	return err
}
