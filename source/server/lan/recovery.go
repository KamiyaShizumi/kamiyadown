package lan

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"time"

	"kamiyadown/task"
)

// ErrInvalidRecoveryCode is returned identically for malformed, missing, revoked, or host-local codes
// so callers cannot enumerate task IDs or credential states.
var ErrInvalidRecoveryCode = errors.New("恢复凭证无效或已撤销")

var recoveryBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// TaskRecoveryStatus exposes non-secret metadata indicating whether a task has an active recovery credential.
type TaskRecoveryStatus struct {
	TaskID     int64  `json:"taskId"`
	Active     bool   `json:"active"`
	Hint       string `json:"hint,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
}

// TaskRecoveryIssue is returned ONCE when creating or rotating a single-task recovery credential.
// The raw Code is never persisted in SQLite, logged, or placed in URLs.
type TaskRecoveryIssue struct {
	TaskID    int64  `json:"taskId"`
	Code      string `json:"code"`
	Hint      string `json:"hint"`
	CreatedAt string `json:"createdAt"`
}

func formatRecoveryCode(raw32 string) string {
	var b strings.Builder
	b.WriteString("KMR")
	for i := 0; i < len(raw32); i += 4 {
		b.WriteByte('-')
		end := i + 4
		if end > len(raw32) {
			end = len(raw32)
		}
		b.WriteString(raw32[i:end])
	}
	return b.String()
}

func normalizeRecoveryCode(raw string) (string, bool) {
	cleaned := strings.ToUpper(strings.TrimSpace(raw))
	cleaned = strings.ReplaceAll(cleaned, "-", "")
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	cleaned = strings.ReplaceAll(cleaned, "\t", "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	if len(cleaned) == 35 && strings.HasPrefix(cleaned, "KMR") {
		cleaned = cleaned[3:]
	}
	if len(cleaned) != 32 {
		return "", false
	}
	for i := 0; i < len(cleaned); i++ {
		c := cleaned[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '2' && c <= '7')) {
			return "", false
		}
	}
	return "KMR-" + cleaned, true
}

func generateRecoverySecret() (canonical, formatted, hint string, err error) {
	buf := make([]byte, 20) // 160 bits of CSPRNG entropy
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", err
	}
	raw32 := recoveryBase32.EncodeToString(buf)
	canonical = "KMR-" + raw32
	formatted = formatRecoveryCode(raw32)
	hint = "…" + raw32[len(raw32)-4:]
	return canonical, formatted, hint, nil
}

// IssueTaskRecovery generates or rotates a single-task independent recovery credential.
// Only the SHA-256 hash and last-4 hint are stored in SQLite.
func IssueTaskRecovery(db *sql.DB, taskID int64, now time.Time) (TaskRecoveryIssue, error) {
	if db == nil || taskID <= 0 {
		return TaskRecoveryIssue{}, errors.New("请提供有效的任务编号")
	}
	canonical, formatted, hint, err := generateRecoverySecret()
	if err != nil {
		return TaskRecoveryIssue{}, fmt.Errorf("生成恢复凭证失败：%w", err)
	}
	nowStr := now.UTC().Format(time.RFC3339)
	hash := hashSessionToken(canonical)
	_, err = db.Exec(
		`INSERT INTO lan_task_recovery(task_id, token_hash, hint, created_at, last_used_at, revoked_at)
		 VALUES(?, ?, ?, ?, '', '')
		 ON CONFLICT(task_id) DO UPDATE SET
		   token_hash = excluded.token_hash,
		   hint = excluded.hint,
		   created_at = excluded.created_at,
		   last_used_at = '',
		   revoked_at = ''`,
		taskID, hash, hint, nowStr,
	)
	if err != nil {
		return TaskRecoveryIssue{}, fmt.Errorf("保存恢复凭证失败：%w", err)
	}
	return TaskRecoveryIssue{
		TaskID:    taskID,
		Code:      formatted,
		Hint:      hint,
		CreatedAt: nowStr,
	}, nil
}

// RevokeTaskRecovery immediately invalidates a task's recovery credential by clearing its hash.
func RevokeTaskRecovery(db *sql.DB, taskID int64, now time.Time) error {
	if db == nil || taskID <= 0 {
		return nil
	}
	nowStr := now.UTC().Format(time.RFC3339)
	_, err := db.Exec(`UPDATE lan_task_recovery SET token_hash = '', hint = '', revoked_at = ? WHERE task_id = ?`, nowStr, taskID)
	return err
}

// DeleteTaskRecovery removes the recovery credential record when a task is deleted.
func DeleteTaskRecovery(db *sql.DB, taskID int64) error {
	if db == nil || taskID <= 0 {
		return nil
	}
	_, err := db.Exec(`DELETE FROM lan_task_recovery WHERE task_id = ?`, taskID)
	return err
}

// ListTaskRecoveryStatuses returns non-secret recovery metadata ONLY for the specified task IDs.
func ListTaskRecoveryStatuses(db *sql.DB, taskIDs []int64) (map[int64]TaskRecoveryStatus, error) {
	out := make(map[int64]TaskRecoveryStatus, len(taskIDs))
	if db == nil || len(taskIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(taskIDs))
	args := make([]any, len(taskIDs))
	for i, id := range taskIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := `SELECT task_id, hint, created_at, last_used_at FROM lan_task_recovery WHERE revoked_at = '' AND token_hash != '' AND task_id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st TaskRecoveryStatus
		st.Active = true
		if err := rows.Scan(&st.TaskID, &st.Hint, &st.CreatedAt, &st.LastUsedAt); err != nil {
			return nil, err
		}
		out[st.TaskID] = st
	}
	return out, rows.Err()
}

// RecoverTaskByCode rebinds ONLY the single LAN task matching rawCode to targetSessionID.
// Host-local tasks (owner_session == "") can never be recovered over LAN.
func RecoverTaskByCode(db *sql.DB, rawCode, targetSessionID string, now time.Time) (*task.TaskInDB, error) {
	if db == nil || strings.TrimSpace(targetSessionID) == "" {
		return nil, ErrInvalidRecoveryCode
	}
	canonical, ok := normalizeRecoveryCode(rawCode)
	if !ok {
		return nil, ErrInvalidRecoveryCode
	}
	hash := hashSessionToken(canonical)

	var taskID int64
	var storedHash string
	err := db.QueryRow(`SELECT task_id, token_hash FROM lan_task_recovery WHERE token_hash = ? AND revoked_at = ''`, hash).Scan(&taskID, &storedHash)
	if err != nil {
		return nil, ErrInvalidRecoveryCode
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return nil, ErrInvalidRecoveryCode
	}

	tk, err := task.GetTask(db, int(taskID))
	if err != nil {
		_ = DeleteTaskRecovery(db, taskID)
		return nil, ErrInvalidRecoveryCode
	}
	// Host-local tasks must never be claimable via LAN recovery credentials.
	if strings.TrimSpace(tk.OwnerSession) == "" {
		return nil, ErrInvalidRecoveryCode
	}

	nowStr := now.UTC().Format(time.RFC3339)
	if _, err := db.Exec(`UPDATE task SET owner_session = ? WHERE id = ?`, targetSessionID, taskID); err != nil {
		return nil, err
	}
	_, _ = db.Exec(`UPDATE lan_task_recovery SET last_used_at = ? WHERE task_id = ?`, nowStr, taskID)
	task.UpdateOwnerSession(taskID, targetSessionID)
	tk.OwnerSession = targetSessionID
	return tk, nil
}
