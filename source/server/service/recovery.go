package service

import (
	"database/sql"
	"os"
	"sync"
	"time"

	"kamiyadown/task"
)

type RecoveryReport struct {
	BootAt                 string `json:"bootAt"`
	ReadyStagedCount       int    `json:"readyStagedCount"`
	ExpiredStagedCount     int    `json:"expiredStagedCount"`
	InterruptedStagedCount int    `json:"interruptedStagedCount"`
	InterruptedDirectCount int    `json:"interruptedDirectCount"`
	InterruptedLocalCount  int    `json:"interruptedLocalCount"`
}

var (
	stateMu        sync.RWMutex
	bootTime       = time.Now().UTC()
	lastReport     = RecoveryReport{BootAt: bootTime.Format(time.RFC3339)}
	activeLogger   *RollingLogger
)

func SetRollingLogger(rl *RollingLogger) {
	stateMu.Lock()
	activeLogger = rl
	stateMu.Unlock()
}

func CloseRollingLogger() {
	stateMu.Lock()
	rl := activeLogger
	activeLogger = nil
	stateMu.Unlock()
	if rl != nil {
		_ = rl.Close()
	}
}

func BootTime() time.Time {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return bootTime
}

func SetRecoveryReport(rep RecoveryReport) {
	stateMu.Lock()
	lastReport = rep
	stateMu.Unlock()
}

func GetRecoveryReport() RecoveryReport {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return lastReport
}

// RecoverPersistedTasks reconciles in-flight and staged tasks after a restart or crash.
// It never silently initiates outbound downloads.
func RecoverPersistedTasks(db *sql.DB, now time.Time) (RecoveryReport, error) {
	rep := RecoveryReport{BootAt: now.UTC().Format(time.RFC3339)}

	// 1. Inspect completed staged tasks and verify their artifact still exists on disk.
	type stagedRow struct {
		id     int64
		folder string
		title  string
		ext    string
		dtype  string
	}
	var readyRows []stagedRow
	rows, err := db.Query(`SELECT id, folder, title, COALESCE(output_ext,''), download_type FROM task WHERE delivery_mode = 'staged' AND status = 'done' AND stage_status = 'ready'`)
	if err == nil {
		for rows.Next() {
			var r stagedRow
			if serr := rows.Scan(&r.id, &r.folder, &r.title, &r.ext, &r.dtype); serr == nil {
				readyRows = append(readyRows, r)
			}
		}
		rows.Close()
	}
	for _, r := range readyRows {
		tk := task.TaskInDB{
			ID: r.id,
			TaskInitOption: task.TaskInitOption{
				Folder:       r.folder,
				Title:        r.title,
				OutputExt:    r.ext,
				DownloadType: r.dtype,
			},
		}
		if info, serr := os.Stat(tk.FilePath()); serr == nil && info.Mode().IsRegular() {
			rep.ReadyStagedCount++
		} else {
			_, _ = db.Exec(`UPDATE task SET stage_status = 'expired', stage_bytes = 0, error_message = ? WHERE id = ?`,
				"主机重启后暂存文件已不存在，请重新下载。", r.id)
			rep.ExpiredStagedCount++
		}
	}

	// 2. Mark interrupted staged tasks as retryable error.
	if res, err := db.Exec(`UPDATE task SET status = 'error', stage_status = 'interrupted', error_message = ? WHERE delivery_mode = 'staged' AND status IN ('waiting', 'running')`,
		"主机重启或异常中断，暂存任务未完成；可点击重试重新下载合并。"); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			rep.InterruptedStagedCount = int(n)
		}
	}

	// 3. Mark interrupted direct tasks (no host copy) as non-resumable and revoke dangling claims.
	if res, err := db.Exec(`UPDATE task SET status = 'error', stage_status = 'interrupted', stage_bytes = 0, error_message = ? WHERE delivery_mode = 'direct' AND (status IN ('waiting', 'running') OR stage_status IN ('awaiting_claim', 'streaming'))`,
		"直传模式不在主机保留副本，主机重启后无法续传；请重新发起下载或改选「主机暂存」。"); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			rep.InterruptedDirectCount = int(n)
		}
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '', last_error = ? WHERE mode = 'direct' AND status IN ('active', 'confirmed', 'streaming')`,
		"主机已重启，直传领取已失效，请重新发起下载或改选主机暂存。")

	// 4. Mark interrupted local tasks.
	if res, err := db.Exec(`UPDATE task SET status = 'error', error_message = ? WHERE status IN ('waiting', 'running')`,
		"主机重启或异常中断，可点击重试。"); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			rep.InterruptedLocalCount = int(n)
		}
	}

	SetRecoveryReport(rep)
	return rep, nil
}
