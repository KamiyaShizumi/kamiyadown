package service

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type RecoveryReport struct {
	BootAt                string `json:"bootAt"`
	LegacyLANCount        int    `json:"legacyLanCount"`
	InterruptedLocalCount int    `json:"interruptedLocalCount"`
	OrphanTempCount       int    `json:"orphanTempCount"`
	OrphanTempBytes       int64  `json:"orphanTempBytes"`
	LedgerWarning         string `json:"ledgerWarning,omitempty"`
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
	rep.OrphanTempCount = lastReport.OrphanTempCount
	rep.OrphanTempBytes = lastReport.OrphanTempBytes
	rep.LedgerWarning = lastReport.LedgerWarning
	lastReport = rep
	stateMu.Unlock()
}

// SetRecoveryOrphanSummary updates only the verified orphan temp counts on the active report.
func SetRecoveryOrphanSummary(count int, bytes int64) {
	stateMu.Lock()
	lastReport.OrphanTempCount = count
	lastReport.OrphanTempBytes = bytes
	stateMu.Unlock()
}

// SetRecoveryLedgerWarning updates only the temp ledger warning message on the active report.
func SetRecoveryLedgerWarning(msg string) {
	stateMu.Lock()
	lastReport.LedgerWarning = msg
	stateMu.Unlock()
}

func GetRecoveryReport() RecoveryReport {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return lastReport
}

func taskColumnsTx(tx *sql.Tx) (map[string]bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(task)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var id, notNull, pk int
		var name, kind string
		var dflt sql.NullString
		if err := rows.Scan(&id, &name, &kind, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return cols, nil
}

// RecoverPersistedTasks reconciles in-flight local tasks after a restart and safely freezes
// any legacy LAN-delivery rows inside ONE atomic SQL transaction without deleting historical data/files.
// Any schema inspection, UPDATE, RowsAffected, or COMMIT failure rolls back the entire transaction
// and leaves the previous successful RecoveryReport intact.
func RecoverPersistedTasks(db *sql.DB, now time.Time) (RecoveryReport, error) {
	rep := RecoveryReport{BootAt: now.UTC().Format(time.RFC3339)}
	if db == nil {
		return rep, errors.New("recovery database is nil")
	}

	tx, err := db.Begin()
	if err != nil {
		return rep, fmt.Errorf("开启恢复事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	cols, err := taskColumnsTx(tx)
	if err != nil {
		return rep, fmt.Errorf("检查任务表字段失败: %w", err)
	}
	hasDeliveryMode := cols["delivery_mode"]
	hasStageStatus := cols["stage_status"]
	hasErrorMessage := cols["error_message"]

	// 1. Freeze any legacy in-flight or awaiting-claim LAN tasks without deleting rows or files.
	if hasDeliveryMode && hasStageStatus && hasErrorMessage {
		const legacyMsg = "该历史任务属于旧版局域网交付模式，当前版本已移除局域网功能；不会自动重新触发。如需保存请作为普通本机任务重新下载。"
		res, execErr := tx.Exec(
			`UPDATE task SET status = 'error', stage_status = 'legacy_removed', error_message = ? WHERE delivery_mode IN ('staged', 'direct', 'lan') AND (status IN ('waiting', 'running') OR stage_status IN ('staging', 'awaiting_claim', 'streaming'))`,
			legacyMsg,
		)
		if execErr != nil {
			return rep, fmt.Errorf("恢复旧版局域网任务状态失败: %w", execErr)
		}
		n, aerr := res.RowsAffected()
		if aerr != nil {
			return rep, fmt.Errorf("读取旧版局域网任务恢复行数失败: %w", aerr)
		}
		if n > 0 {
			rep.LegacyLANCount = int(n)
		}
	}

	// 2. Mark interrupted local tasks as retryable error.
	var res sql.Result
	var execErr error
	if hasErrorMessage {
		res, execErr = tx.Exec(
			`UPDATE task SET status = 'error', error_message = ? WHERE status IN ('waiting', 'running')`,
			"程序重启或异常中断，可点击重试。",
		)
	} else {
		res, execErr = tx.Exec(`UPDATE task SET status = 'error' WHERE status IN ('waiting', 'running')`)
	}
	if execErr != nil {
		return rep, fmt.Errorf("恢复中断任务状态失败: %w", execErr)
	}
	n, aerr := res.RowsAffected()
	if aerr != nil {
		return rep, fmt.Errorf("读取中断任务恢复行数失败: %w", aerr)
	}
	if n > 0 {
		rep.InterruptedLocalCount = int(n)
	}

	if err := tx.Commit(); err != nil {
		return rep, fmt.Errorf("提交恢复事务失败: %w", err)
	}
	SetRecoveryReport(rep)
	return rep, nil
}
