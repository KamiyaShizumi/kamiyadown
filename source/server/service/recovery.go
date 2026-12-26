package service

import (
	"database/sql"
	"sync"
	"sync/atomic"
	"time"
)

type RecoveryReport struct {
	BootAt                string `json:"bootAt"`
	LegacyLANCount        int    `json:"legacyLanCount"`
	InterruptedLocalCount int    `json:"interruptedLocalCount"`
}

var (
	stateMu      sync.RWMutex
	bootTime     = time.Now().UTC()
	lastReport   = RecoveryReport{BootAt: bootTime.Format(time.RFC3339)}
	activeLogger *RollingLogger
	lastActNano  atomic.Int64
)

func init() {
	TouchActivity()
}

// TouchActivity records the latest API or CLI heartbeat timestamp for managed idle shutdown.
func TouchActivity() {
	lastActNano.Store(time.Now().UnixNano())
}

// LastActivity returns the timestamp of the latest recorded activity.
func LastActivity() time.Time {
	n := lastActNano.Load()
	if n <= 0 {
		return bootTime
	}
	return time.Unix(0, n)
}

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

func taskHasColumn(db *sql.DB, col string) bool {
	rows, err := db.Query(`PRAGMA table_info(task)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var id, notNull, pk int
		var name, kind string
		var dflt sql.NullString
		if err := rows.Scan(&id, &name, &kind, &notNull, &dflt, &pk); err == nil && name == col {
			return true
		}
	}
	return false
}

// RecoverPersistedTasks reconciles in-flight local tasks after a restart and safely freezes
// any legacy LAN-delivery rows without deleting historical data/files or re-triggering LAN jobs.
func RecoverPersistedTasks(db *sql.DB, now time.Time) (RecoveryReport, error) {
	rep := RecoveryReport{BootAt: now.UTC().Format(time.RFC3339)}

	hasDeliveryMode := taskHasColumn(db, "delivery_mode")
	hasStageStatus := taskHasColumn(db, "stage_status")
	hasErrorMessage := taskHasColumn(db, "error_message")

	// 1. Freeze any legacy in-flight or awaiting-claim LAN tasks without deleting rows or files.
	if hasDeliveryMode && hasStageStatus && hasErrorMessage {
		const legacyMsg = "该历史任务属于旧版局域网交付模式，当前版本已移除局域网功能；不会自动重新触发。如需保存请作为普通本机任务重新下载。"
		if res, err := db.Exec(
			`UPDATE task SET status = 'error', stage_status = 'legacy_removed', error_message = ? WHERE delivery_mode IN ('staged', 'direct', 'lan') AND (status IN ('waiting', 'running') OR stage_status IN ('staging', 'awaiting_claim', 'streaming'))`,
			legacyMsg,
		); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				rep.LegacyLANCount = int(n)
			}
		}
	}

	// 2. Mark interrupted local tasks as retryable error.
	if hasErrorMessage {
		if res, err := db.Exec(
			`UPDATE task SET status = 'error', error_message = ? WHERE status IN ('waiting', 'running')`,
			"程序重启或异常中断，可点击重试。",
		); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				rep.InterruptedLocalCount = int(n)
			}
		}
	} else {
		if res, err := db.Exec(`UPDATE task SET status = 'error' WHERE status IN ('waiting', 'running')`); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				rep.InterruptedLocalCount = int(n)
			}
		}
	}

	SetRecoveryReport(rep)
	return rep, nil
}
