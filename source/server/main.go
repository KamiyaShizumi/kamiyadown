package main

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"kamiyadown/danmaku"
	"kamiyadown/lan"
	"kamiyadown/router"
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

var host = flag.String("host", "127.0.0.1", "HTTP 监听地址，默认仅本机")
var background = flag.Bool("background", false, "在后台启动，不打开浏览器")
var headless = flag.Bool("headless", false, "不显示托盘，用于本地验证")
var port = flag.Int("port", HTTP_PORT, "HTTP 服务端口")
var urlLocal string
var urlLocalUnix string
var listener net.Listener

func main() {
	flag.Parse()
	// Windows logon starts apps from a different directory. Resolve all assets
	// and the database relative to the executable before doing any work.
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.Chdir(filepath.Dir(executable)); err != nil {
		log.Fatal(err)
	}
	urlLocal = fmt.Sprintf("http://127.0.0.1:%d", *port)
	urlLocalUnix = fmt.Sprintf("%s?___%d", urlLocal, time.Now().UnixMilli())
	// Reserve the port before touching SQLite. A second launch must never
	// reset the first instance's active tasks.
	listener, err = net.Listen("tcp", net.JoinHostPort(*host, strconv.Itoa(*port)))
	if err != nil {
		log.Printf("无法监听端口 %d：%v", *port, err)
		if !*background && !*headless {
			util.ShowStartupError(fmt.Sprintf("无法使用端口 %d。请先从托盘退出已运行的 kamiyadown，再打开当前版本。\n\n也可以使用 --port 参数指定其他端口。", *port))
		}
		return
	}
	checkFFmpeg()
	if *headless {
		mustInitTables()
		mustRunServer()
		select {}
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
	http.Handle("/", http.FileServer(http.Dir("static")))
	// 后端接口服务
	http.Handle("/api/", router.ProtectAPI(http.StripPrefix("/api", router.API())))
	// 启动 HTTP 服务器
	go func() {
		server := &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
		err := server.Serve(listener)
		if err != nil {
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
		"create_at" text NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		log.Fatalln("create table task:", err)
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
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_lan_claim_task_id ON lan_claim(task_id)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_lan_claim_status_expires ON lan_claim(status, expires_at)`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_delivery_stage ON task(delivery_mode, stage_status)`)

	if _, err := util.GetCurrentFolder(db); err != nil {
		log.Fatalln("util.GetCurrentFolder:", err)
	}

	if err := initHistoryTask(db); err != nil {
		log.Fatalln("initHistoryTask:", err)
	}

	// 添加可能缺失的列（用于数据库迁移）
	if err := addMissingColumns(db); err != nil {
		log.Fatalln("addMissingColumns:", err)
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
	if err := lan.GlobalManager.InitFromDB(db, *port); err != nil {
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
