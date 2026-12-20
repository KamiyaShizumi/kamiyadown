package lan

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"kamiyadown/task"
)

const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

type Claim struct {
	Code             string `json:"code"`
	TaskID           int64  `json:"taskId"`
	Mode             string `json:"mode"`
	Status           string `json:"status"` // active | confirmed | streaming | interrupted | completed | revoked | expired
	ExpiresAt        string `json:"expiresAt"`
	CreatedAt        string `json:"createdAt"`
	ConfirmedAt      string `json:"confirmedAt,omitempty"`
	LastError        string `json:"lastError,omitempty"`
	TransferredBytes int64  `json:"transferredBytes"`
	TotalBytes       int64  `json:"totalBytes"`
	Resumable        bool   `json:"resumable"`
	DownloadToken    string `json:"-"`

	// Enriched view fields
	ClaimURL     string `json:"claimUrl,omitempty"`
	Title        string `json:"title,omitempty"`
	OutputExt    string `json:"outputExt,omitempty"`
	StreamInfo   string `json:"streamInfo,omitempty"`
	StageStatus  string `json:"stageStatus,omitempty"`
	TaskStatus   string `json:"taskStatus,omitempty"`
	StageBytes   int64  `json:"stageBytes,omitempty"`
	CanDownload  bool   `json:"canDownload"`
	StatusReason string `json:"statusReason,omitempty"`
}

func GenerateCode() (string, error) {
	raw := make([]byte, 16)
	max := big.NewInt(int64(len(codeAlphabet)))
	for i := range raw {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		raw[i] = codeAlphabet[n.Int64()]
	}
	s := string(raw)
	return fmt.Sprintf("%s-%s-%s-%s", s[0:4], s[4:8], s[8:12], s[12:16]), nil
}

func NormalizeCode(raw string) string {
	clean := strings.ToUpper(strings.TrimSpace(raw))
	clean = strings.ReplaceAll(clean, "-", "")
	clean = strings.ReplaceAll(clean, " ", "")
	if len(clean) != 16 {
		return ""
	}
	for i := 0; i < len(clean); i++ {
		if !strings.ContainsRune(codeAlphabet, rune(clean[i])) {
			return ""
		}
	}
	return fmt.Sprintf("%s-%s-%s-%s", clean[0:4], clean[4:8], clean[8:12], clean[12:16])
}

func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func TokensEqual(a, b string) bool {
	if a == "" || b == "" || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func enrichClaim(db *sql.DB, c *Claim, baseURL string) {
	if baseURL != "" {
		c.ClaimURL = strings.TrimRight(baseURL, "/") + "/claim?code=" + c.Code
	}
	tk, err := task.GetTask(db, int(c.TaskID))
	if err != nil {
		c.CanDownload = false
		c.StatusReason = "关联任务不存在或已被删除"
		return
	}
	c.Title = tk.Title
	c.OutputExt = tk.EffectiveOutputExt()
	c.StreamInfo = tk.StreamInfo
	c.StageStatus = tk.StageStatus
	c.TaskStatus = string(tk.Status)
	c.StageBytes = tk.StageBytes

	if c.Status == "revoked" {
		c.CanDownload = false
		c.StatusReason = "该领取码已被主机撤销"
		return
	}
	if c.Status == "expired" || isExpired(c.ExpiresAt, time.Now().UTC()) {
		c.Status = "expired"
		c.CanDownload = false
		c.StatusReason = "该领取码已过期"
		return
	}
	if c.Mode == "staged" {
		switch tk.StageStatus {
		case "ready":
			c.CanDownload = true
			c.StatusReason = "主机已暂存完成，确认后即可下载（支持断点续传）"
		case "staging":
			c.CanDownload = false
			c.StatusReason = "主机正在后台下载并封装成品，请稍后刷新状态"
		case "cleaned":
			c.CanDownload = false
			c.StatusReason = "主机已清理该暂存文件"
		case "expired":
			c.CanDownload = false
			c.StatusReason = "主机暂存已过期并清理"
		case "canceled":
			c.CanDownload = false
			c.StatusReason = "主机已取消该任务"
		default:
			c.CanDownload = false
			c.StatusReason = "暂存任务尚未就绪"
		}
		return
	}

	// direct mode
	if tk.Status == "canceled" || tk.StageStatus == "revoked" || tk.StageStatus == "canceled" {
		c.CanDownload = false
		c.StatusReason = "主机已取消该直传任务"
		return
	}
	if !GlobalManager.HasDirectSource(c.TaskID) {
		c.CanDownload = false
		c.StatusReason = "直传源地址已过期或主机已重启，请重新创建任务"
		return
	}
	if c.Status == "interrupted" {
		c.CanDownload = true
		if c.Resumable {
			c.StatusReason = fmt.Sprintf("上次直传中断（已发送 %d 字节，主机不留副本），来源支持 Range 续传", c.TransferredBytes)
		} else {
			c.StatusReason = fmt.Sprintf("上次直传中断（已发送 %d 字节，主机不留副本），来源不支持续传，需从头重传", c.TransferredBytes)
		}
		return
	}
	c.CanDownload = true
	c.StatusReason = "确认领取后主机将边下载边传输，不在主机保留完整副本"
}

func isExpired(expiresAt string, now time.Time) bool {
	if strings.TrimSpace(expiresAt) == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		return false
	}
	return !now.Before(t)
}

func CreateClaim(db *sql.DB, tk *task.TaskInDB, ttlMinutes int, baseURL string) (*Claim, error) {
	if tk == nil {
		return nil, errors.New("任务不存在")
	}
	mode := tk.EffectiveDeliveryMode()
	if mode != "direct" && mode != "staged" {
		return nil, errors.New("本机保存任务不支持生成局域网领取码")
	}
	if tk.Status == "canceled" || tk.StageStatus == "cleaned" || tk.StageStatus == "expired" {
		return nil, errors.New("任务已取消、已过期或已清理，无法生成领取码")
	}
	if mode == "direct" && !GlobalManager.HasDirectSource(tk.ID) {
		return nil, errors.New("直传源地址不可用，请重新创建任务")
	}
	if ttlMinutes <= 0 {
		ttlMinutes = 30
	}
	code, err := GenerateCode()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(time.Duration(ttlMinutes) * time.Minute)
	if tk.StageExpiresAt != "" {
		if stageExp, perr := time.Parse(time.RFC3339, tk.StageExpiresAt); perr == nil && stageExp.Before(expiresAt) {
			expiresAt = stageExp
		}
	}
	expStr := expiresAt.Format(time.RFC3339)
	createdStr := now.Format(time.RFC3339)

	// Revoke previous active claims for direct mode so only one live claim code is active at a time.
	if mode == "direct" {
		_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE task_id = ? AND status IN ('active', 'confirmed')`, tk.ID)
	}

	_, err = db.Exec(`INSERT INTO lan_claim(code, task_id, mode, status, expires_at, created_at) VALUES(?,?,?,?,?,?)`,
		code, tk.ID, mode, "active", expStr, createdStr,
	)
	if err != nil {
		return nil, err
	}
	return GetClaimByCode(db, code, baseURL)
}

func scanClaim(row interface{ Scan(...any) error }) (*Claim, error) {
	var c Claim
	var resInt int
	err := row.Scan(
		&c.Code, &c.TaskID, &c.Mode, &c.Status, &c.ExpiresAt, &c.CreatedAt,
		&c.ConfirmedAt, &c.LastError, &c.TransferredBytes, &c.TotalBytes, &resInt, &c.DownloadToken,
	)
	if err != nil {
		return nil, err
	}
	c.Resumable = resInt != 0
	return &c, nil
}

func GetClaimByCode(db *sql.DB, rawCode string, baseURL string) (*Claim, error) {
	code := NormalizeCode(rawCode)
	if code == "" {
		return nil, errors.New("领取码格式无效")
	}
	row := db.QueryRow(`SELECT code, task_id, mode, status, expires_at, created_at, confirmed_at, last_error, transferred_bytes, total_bytes, resumable, download_token FROM lan_claim WHERE code = ?`, code)
	c, err := scanClaim(row)
	if err == sql.ErrNoRows {
		return nil, errors.New("领取码不存在")
	}
	if err != nil {
		return nil, err
	}
	if (c.Status == "active" || c.Status == "confirmed") && isExpired(c.ExpiresAt, time.Now().UTC()) {
		c.Status = "expired"
		_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE code = ?`, c.Code)
	}
	enrichClaim(db, c, baseURL)
	return c, nil
}

func ListClaims(db *sql.DB, taskID int64, baseURL string) ([]Claim, error) {
	query := `SELECT code, task_id, mode, status, expires_at, created_at, confirmed_at, last_error, transferred_bytes, total_bytes, resumable, download_token FROM lan_claim`
	var args []any
	if taskID > 0 {
		query += ` WHERE task_id = ?`
		args = append(args, taskID)
	}
	query += ` ORDER BY created_at DESC LIMIT 200`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Claim{}
	for rows.Next() {
		c, serr := scanClaim(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	now := time.Now().UTC()
	for i := range out {
		if (out[i].Status == "active" || out[i].Status == "confirmed") && isExpired(out[i].ExpiresAt, now) {
			out[i].Status = "expired"
			_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE code = ?`, out[i].Code)
		}
		enrichClaim(db, &out[i], baseURL)
	}
	return out, nil
}

func ConfirmClaim(db *sql.DB, rawCode string, baseURL string) (*Claim, error) {
	c, err := GetClaimByCode(db, rawCode, baseURL)
	if err != nil {
		return nil, err
	}
	if !c.CanDownload {
		return nil, errors.New(c.StatusReason)
	}
	token, err := GenerateToken()
	if err != nil {
		return nil, err
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	_, err = db.Exec(`UPDATE lan_claim SET status = 'confirmed', confirmed_at = ?, download_token = ?, last_error = '' WHERE code = ?`,
		nowStr, token, c.Code,
	)
	if err != nil {
		return nil, err
	}
	return GetClaimByCode(db, c.Code, baseURL)
}

func RevokeClaim(db *sql.DB, rawCode string) error {
	code := NormalizeCode(rawCode)
	if code == "" {
		return errors.New("领取码格式无效")
	}
	GlobalManager.CancelStreamByCode(code)
	res, err := db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE code = ? AND status != 'revoked'`, code)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("领取码不存在或已撤销")
	}
	return nil
}

func UpdateClaimTransfer(db *sql.DB, code string, status string, transferred, total int64, resumable bool, lastErr string) {
	if db == nil || code == "" {
		return
	}
	resInt := 0
	if resumable {
		resInt = 1
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = ?, transferred_bytes = ?, total_bytes = ?, resumable = ?, last_error = ? WHERE code = ?`,
		status, transferred, total, resInt, lastErr, code,
	)
}
