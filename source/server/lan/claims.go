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
	Recoverable      bool   `json:"recoverable"`
	RecoveryHint     string `json:"recoveryHint,omitempty"`
	StreamingMux     bool   `json:"streamingMux,omitempty"`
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

const claimWithTaskSelect = `SELECT
	c.code, c.task_id, c.mode, c.status, c.expires_at, c.created_at,
	c.confirmed_at, c.last_error, c.transferred_bytes, c.total_bytes, c.resumable, c.download_token,
	t.id, t.title, t.status, t.folder, t.download_type,
	COALESCE(t.output_ext,''), COALESCE(t.stream_info,''),
	COALESCE(t.include_danmaku,0),
	COALESCE(t.delivery_mode,''), COALESCE(t.stage_status,''), COALESCE(t.stage_expires_at,''), COALESCE(t.stage_bytes,0)
FROM lan_claim c LEFT JOIN task t ON c.task_id = t.id`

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

func scanClaimWithTask(row interface{ Scan(...any) error }) (*Claim, *task.TaskInDB, error) {
	var c Claim
	var resInt int
	var taskID sql.NullInt64
	var title, status, folder, downloadType, outputExt, streamInfo sql.NullString
	var incDanmaku sql.NullInt64
	var deliveryMode, stageStatus, stageExpiresAt sql.NullString
	var stageBytes sql.NullInt64

	err := row.Scan(
		&c.Code, &c.TaskID, &c.Mode, &c.Status, &c.ExpiresAt, &c.CreatedAt,
		&c.ConfirmedAt, &c.LastError, &c.TransferredBytes, &c.TotalBytes, &resInt, &c.DownloadToken,
		&taskID, &title, &status, &folder, &downloadType,
		&outputExt, &streamInfo,
		&incDanmaku,
		&deliveryMode, &stageStatus, &stageExpiresAt, &stageBytes,
	)
	if err != nil {
		return nil, nil, err
	}
	c.Resumable = resInt != 0
	if !taskID.Valid {
		return &c, nil, nil
	}
	tk := &task.TaskInDB{
		ID: taskID.Int64,
		TaskInitOption: task.TaskInitOption{
			Title:          title.String,
			Status:         task.TaskStatus(status.String),
			Folder:         folder.String,
			DownloadType:   downloadType.String,
			OutputExt:      outputExt.String,
			StreamInfo:     streamInfo.String,
			IncludeDanmaku: incDanmaku.Int64 != 0,
			DeliveryMode:   deliveryMode.String,
			StageStatus:    stageStatus.String,
			StageExpiresAt: stageExpiresAt.String,
			StageBytes:     stageBytes.Int64,
		},
	}
	return &c, tk, nil
}

func enrichClaimFromTask(c *Claim, tk *task.TaskInDB, baseURL string, now time.Time) {
	if baseURL != "" {
		c.ClaimURL = strings.TrimRight(baseURL, "/") + "/claim?code=" + c.Code
	}
	if tk == nil {
		c.CanDownload = false
		c.Recoverable = false
		c.StatusReason = "关联任务不存在或已被删除"
		c.RecoveryHint = "无法恢复，请重新创建任务"
		return
	}
	c.Title = tk.Title
	c.OutputExt = tk.EffectiveOutputExt()
	c.StreamInfo = tk.StreamInfo
	c.StageStatus = tk.StageStatus
	c.TaskStatus = string(tk.Status)
	c.StageBytes = tk.StageBytes
	if c.Mode == "direct" {
		c.StreamingMux = DirectNeedsMux(tk.DownloadType, c.OutputExt, tk.IncludeDanmaku)
		if c.StreamingMux {
			c.Resumable = false
		}
	}

	if c.Status == "streaming" {
		if live, ok := GlobalManager.ActiveTransferBytes(c.Code); ok && live > c.TransferredBytes {
			c.TransferredBytes = live
		}
	}

	if c.Status == "revoked" {
		c.CanDownload = false
		c.Recoverable = false
		c.StatusReason = "该领取码已被主机撤销"
		c.RecoveryHint = "无法恢复，如需下载请由主机重新生成领取码"
		return
	}
	if c.Status == "expired" || isExpired(c.ExpiresAt, now) {
		c.Status = "expired"
		c.CanDownload = false
		c.Recoverable = false
		c.StatusReason = "该领取码已过期"
		c.RecoveryHint = "无法恢复，请由主机重新生成领取码或重新创建任务"
		return
	}

	if c.Mode == "staged" {
		switch tk.StageStatus {
		case "ready":
			c.CanDownload = true
			c.Recoverable = true
			c.Resumable = true
			c.StatusReason = "主机已暂存完成，确认后即可下载（支持断点续传）"
			c.RecoveryHint = "主机暂存成品完好，支持 Range 断点续传与重试"
		case "staging":
			c.CanDownload = false
			c.Recoverable = false
			c.StatusReason = "主机正在后台下载并封装成品，请稍后刷新状态"
			c.RecoveryHint = "请等待主机暂存完成后领取"
		case "cleaned":
			c.CanDownload = false
			c.Recoverable = false
			c.StatusReason = "主机已清理该暂存文件"
			c.RecoveryHint = "无法恢复，请重新创建任务"
		case "expired":
			c.CanDownload = false
			c.Recoverable = false
			c.StatusReason = "主机暂存已过期并清理"
			c.RecoveryHint = "无法恢复，请重新创建任务"
		case "canceled":
			c.CanDownload = false
			c.Recoverable = false
			c.StatusReason = "主机已取消该任务"
			c.RecoveryHint = "无法恢复，请重新创建任务"
		default:
			c.CanDownload = false
			c.Recoverable = false
			c.StatusReason = "暂存任务尚未就绪"
			c.RecoveryHint = "无法直接领取，请在主机检查任务状态"
		}
		return
	}

	// direct mode
	if tk.Status == "canceled" || tk.StageStatus == "revoked" || tk.StageStatus == "canceled" {
		c.CanDownload = false
		c.Recoverable = false
		c.StatusReason = "主机已取消该直传任务"
		c.RecoveryHint = "无法恢复，请重新创建任务"
		return
	}
	if !GlobalManager.HasDirectSource(c.TaskID) {
		c.CanDownload = false
		c.Recoverable = false
		c.StatusReason = "直传源地址已过期、被拒绝或主机已重启，请重新创建任务"
		c.RecoveryHint = "上游授权链接已失效或主机已重启，不可恢复，请重新解析并创建任务"
		return
	}
	if c.StreamingMux {
		c.CanDownload = true
		c.Recoverable = true
		c.Resumable = false
		if c.Status == "interrupted" {
			c.StatusReason = fmt.Sprintf("上次流式封装直传中断（已发送 %d 字节，主机不留副本），不支持字节断点续传", c.TransferredBytes)
			c.RecoveryHint = "流式封装（fMP4/MKV）不支持断点续传；可重新确认从头传输，或改选「主机暂存」"
			return
		}
		c.StatusReason = "确认领取后主机将使用 FFmpeg 有界缓冲流式封装并直传，不在主机保留完整副本（不支持断点续传）"
		c.RecoveryHint = "流式封装不支持字节断点续传；如需稳定续传请在主机改选「主机暂存」"
		return
	}
	if c.Status == "interrupted" {
		c.CanDownload = true
		c.Recoverable = true
		if c.Resumable {
			c.StatusReason = fmt.Sprintf("上次直传中断（已发送 %d 字节，主机不留副本），来源支持 Range 续传", c.TransferredBytes)
			c.RecoveryHint = "连接短暂中断，来源支持 Range 断点续传，可直接重试续传（主机不留副本）"
		} else {
			c.StatusReason = fmt.Sprintf("上次直传中断（已发送 %d 字节，主机不留副本），来源不支持续传，需从头重传", c.TransferredBytes)
			c.RecoveryHint = "连接中断，上游不支持断点续传，可重新确认从头下载（主机不留副本）"
		}
		return
	}
	c.CanDownload = true
	c.Recoverable = true
	c.StatusReason = "确认领取后主机将边下载边传输，不在主机保留完整副本"
	c.RecoveryHint = "上游支持 Range 时可断点续传（主机不留副本）"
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
	c := &Claim{
		Code:      code,
		TaskID:    tk.ID,
		Mode:      mode,
		Status:    "active",
		ExpiresAt: expStr,
		CreatedAt: createdStr,
	}
	enrichClaimFromTask(c, tk, baseURL, now)
	return c, nil
}

func getClaimWithTask(db *sql.DB, rawCode string, baseURL string) (*Claim, *task.TaskInDB, error) {
	code := NormalizeCode(rawCode)
	if code == "" {
		return nil, nil, errors.New("领取码格式无效")
	}
	row := db.QueryRow(claimWithTaskSelect+` WHERE c.code = ?`, code)
	c, tk, err := scanClaimWithTask(row)
	if err == sql.ErrNoRows {
		return nil, nil, errors.New("领取码不存在")
	}
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	if (c.Status == "active" || c.Status == "confirmed") && isExpired(c.ExpiresAt, now) {
		c.Status = "expired"
		_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE code = ?`, c.Code)
	}
	enrichClaimFromTask(c, tk, baseURL, now)
	return c, tk, nil
}

func GetClaimByCode(db *sql.DB, rawCode string, baseURL string) (*Claim, error) {
	c, _, err := getClaimWithTask(db, rawCode, baseURL)
	return c, err
}

func ListClaims(db *sql.DB, taskID int64, baseURL string) ([]Claim, error) {
	query := claimWithTaskSelect
	var args []any
	if taskID > 0 {
		query += ` WHERE c.task_id = ?`
		args = append(args, taskID)
	}
	query += ` ORDER BY c.created_at DESC LIMIT 200`
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rowPair struct {
		claim Claim
		task  *task.TaskInDB
	}
	pairs := make([]rowPair, 0, 32)
	for rows.Next() {
		c, tk, serr := scanClaimWithTask(rows)
		if serr != nil {
			return nil, serr
		}
		pairs = append(pairs, rowPair{claim: *c, task: tk})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	now := time.Now().UTC()
	var expiredCodes []any
	out := make([]Claim, len(pairs))
	for i := range pairs {
		c := pairs[i].claim
		if (c.Status == "active" || c.Status == "confirmed") && isExpired(c.ExpiresAt, now) {
			c.Status = "expired"
			expiredCodes = append(expiredCodes, c.Code)
		}
		enrichClaimFromTask(&c, pairs[i].task, baseURL, now)
		out[i] = c
	}
	if len(expiredCodes) > 0 {
		placeholders := make([]string, len(expiredCodes))
		for i := range expiredCodes {
			placeholders[i] = "?"
		}
		_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE code IN (`+strings.Join(placeholders, ",")+`)`, expiredCodes...)
	}
	return out, nil
}

func ConfirmClaim(db *sql.DB, rawCode string, baseURL string) (*Claim, error) {
	c, tk, err := getClaimWithTask(db, rawCode, baseURL)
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
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	_, err = db.Exec(`UPDATE lan_claim SET status = 'confirmed', confirmed_at = ?, download_token = ?, last_error = '' WHERE code = ? AND status != 'revoked'`,
		nowStr, token, c.Code,
	)
	if err != nil {
		return nil, err
	}
	c.Status = "confirmed"
	c.ConfirmedAt = nowStr
	c.DownloadToken = token
	c.LastError = ""
	enrichClaimFromTask(c, tk, baseURL, now)
	return c, nil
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
	if status == "revoked" {
		_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', transferred_bytes = ?, total_bytes = ?, resumable = 0, last_error = ?, download_token = '' WHERE code = ?`,
			transferred, total, lastErr, code,
		)
		return
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = ?, transferred_bytes = ?, total_bytes = ?, resumable = ?, last_error = ? WHERE code = ? AND status != 'revoked'`,
		status, transferred, total, resInt, lastErr, code,
	)
}
