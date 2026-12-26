// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package task

import (
	"kamiyadown/bilibili"
	"kamiyadown/common"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TaskInitOption 创建任务时需要从 POST 请求获取的参数
type TaskInitOption struct {
	Bvid            string             `json:"bvid"`
	Cid             int                `json:"cid"`
	Format          common.MediaFormat `json:"format"`
	Title           string             `json:"title"`
	Owner           string             `json:"owner"`
	Cover           string             `json:"cover"`
	Status          TaskStatus         `json:"status"`
	Folder          string             `json:"folder"`
	Audio           string             `json:"audio"`
	Video           string             `json:"video"`
	AudioBackupURLs []string           `json:"audioBackupUrls,omitempty"`
	VideoBackupURLs []string           `json:"videoBackupUrls,omitempty"`
	AudioCodec      string             `json:"audioCodec,omitempty"`
	AudioID         int                `json:"audioId,omitempty"`
	AudioLabel      string             `json:"audioLabel,omitempty"`
	AudioBitrate    int                `json:"audioBitrate,omitempty"`
	VideoCodec      string             `json:"videoCodec,omitempty"`
	VideoLabel      string             `json:"videoLabel,omitempty"`
	VideoBitrate    int                `json:"videoBitrate,omitempty"`
	OutputExt       string             `json:"outputExt,omitempty"`
	StreamInfo      string             `json:"streamInfo,omitempty"`
	ErrorMessage    string             `json:"errorMessage,omitempty"`
	IncludeDanmaku  bool               `json:"includeDanmaku,omitempty"`
	DanmakuStatus   string             `json:"danmakuStatus,omitempty"`
	DanmakuCount    int                `json:"danmakuCount,omitempty"`
	VideoWidth      int                `json:"videoWidth,omitempty"`
	VideoHeight     int                `json:"videoHeight,omitempty"`
	Epid            int                `json:"epid,omitempty"`
	RetryOf               int64              `json:"retryOf,omitempty"`
	RetryChildID          int64              `json:"retryChildId,omitempty"`
	RetryChildStatus      string             `json:"retryChildStatus,omitempty"`
	RetryChildStageStatus string             `json:"retryChildStageStatus,omitempty"`
	DeliveryMode          string             `json:"deliveryMode,omitempty"` // "" / "local" | "direct" | "staged"
	DirectBufferTier   string             `json:"directBufferTier,omitempty"`
	StageStatus        string             `json:"stageStatus,omitempty"`
	StageExpiresAt     string             `json:"stageExpiresAt,omitempty"`
	StageBytes         int64              `json:"stageBytes,omitempty"`
	StageSpaceStatus   string             `json:"stageSpaceStatus,omitempty"`   // sufficient | tight | insufficient | unknown
	StageSizeBasis     string             `json:"stageSizeBasis,omitempty"`     // known | estimated | unknown
	StageRequiredBytes int64              `json:"stageRequiredBytes,omitempty"` // reserved peak bytes
	QueuePriority         int64              `json:"queuePriority,omitempty"`      // higher runs next; 0 = FIFO
	QueuePosition         int                `json:"queuePosition,omitempty"`      // live 1-based waiting position (relative to visible owner)
	QueueHeld             bool               `json:"queueHeld,omitempty"`          // live held flag (waiting only, never holds a slot)
	ConfiguredConnections int                `json:"configuredConnections,omitempty"` // response-enriched (non-DB)
	EffectiveConnections  int                `json:"effectiveConnections,omitempty"`  // response-enriched (non-DB)
	ActiveConnections     int                `json:"activeConnections,omitempty"`     // response-enriched (non-DB)
	ThrottleReason        string             `json:"throttleReason,omitempty"`        // response-enriched (non-DB, sanitized)
	CooldownUntil         string             `json:"cooldownUntil,omitempty"`         // response-enriched (non-DB, RFC3339Nano, retained past expiry)
	DirectDualTrackAbort  bool               `json:"directDualTrackAbort,omitempty"`  // response-enriched (non-DB)
	MultiTrack            *MultiTrackSpec    `json:"multiTrack,omitempty"`         // opt-in MKV-only multi-track manifest
	EstimatedBytes        int64              `json:"estimatedBytes,omitempty"`     // createTask input only
	KnownBytes         int64              `json:"knownBytes,omitempty"`         // createTask input only
	OwnerSession       string             `json:"ownerSession,omitempty"`
	Duration         int                `json:"duration"`
	DownloadType     string             `json:"downloadType"`
}

func (task *TaskInDB) EffectiveDeliveryMode() string {
	switch strings.ToLower(strings.TrimSpace(task.DeliveryMode)) {
	case "direct":
		return "direct"
	case "staged":
		return "staged"
	default:
		return "local"
	}
}

// TaskInDB 任务数据库中的数据
type TaskInDB struct {
	TaskInitOption
	ID       int64     `json:"id"`
	CreateAt time.Time `json:"createAt"`
}

func (task *TaskInDB) EffectiveOutputExt() string {
	switch strings.ToLower(task.OutputExt) {
	case ".mp4", ".mkv", ".m4a", ".flac":
		return strings.ToLower(task.OutputExt)
	}
	if task.DownloadType == "audio" {
		return ".m4a"
	}
	return ".mp4"
}

func (task *TaskInDB) FilePath() string {
	return filepath.Join(task.Folder,
		fmt.Sprintf("%s %s%s", task.Title,
			strings.Replace(base64.StdEncoding.EncodeToString([]byte(strconv.FormatInt(task.ID, 10))), "=", "", -1),
			task.EffectiveOutputExt(),
		),
	)
}

func (task *TaskInDB) SidecarDanmakuPath() string {
	fp := task.FilePath()
	return strings.TrimSuffix(fp, filepath.Ext(fp)) + ".ass"
}

func (task *TaskInDB) RetryKey() string {
	dt := task.DownloadType
	if dt == "" {
		dt = "merge"
	}
	inc := dt != "audio" && task.IncludeDanmaku
	return fmt.Sprintf("%s|%d|%s|%d|%s|%t", strings.TrimSpace(task.Bvid), task.Cid, dt, task.Format, task.EffectiveOutputExt(), inc)
}

// done | waiting | running | error | canceled
type TaskStatus string

const insertTaskV9SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of,delivery_mode,stage_status,stage_expires_at,stage_bytes,owner_session,stage_space_status,stage_size_basis,stage_required_bytes,queue_priority,multi_track_json,audio_id,direct_buffer_tier) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskV8SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of,delivery_mode,stage_status,stage_expires_at,stage_bytes,owner_session,stage_space_status,stage_size_basis,stage_required_bytes,queue_priority,multi_track_json) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskV7SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of,delivery_mode,stage_status,stage_expires_at,stage_bytes,owner_session,stage_space_status,stage_size_basis,stage_required_bytes,queue_priority) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskV6SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of,delivery_mode,stage_status,stage_expires_at,stage_bytes,owner_session,stage_space_status,stage_size_basis,stage_required_bytes) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskV5SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of,delivery_mode,stage_status,stage_expires_at,stage_bytes,owner_session) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskV4SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of,delivery_mode,stage_status,stage_expires_at,stage_bytes) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskV3SQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height,epid,video_codec,audio_codec,retry_of) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskSQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type,output_ext,stream_info,error_message,include_danmaku,danmaku_status,danmaku_count,video_width,video_height) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
const insertTaskLegacySQL = `INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type) VALUES(?,?,?,?,?,?,?,?,?,?)`

type sqlExecutor interface {
	Exec(string, ...any) (sql.Result, error)
}

func (t *Task) insert(db sqlExecutor) error {
	inc := 0
	if t.IncludeDanmaku {
		inc = 1
	}
	mtJSON := ""
	if t.MultiTrack != nil && len(t.MultiTrack.Tracks) > 0 {
		if raw, merr := json.Marshal(t.MultiTrack); merr == nil {
			mtJSON = string(raw)
		}
	}
	result, err := db.Exec(insertTaskV9SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf, t.DeliveryMode, t.StageStatus, t.StageExpiresAt, t.StageBytes, t.OwnerSession, t.StageSpaceStatus, t.StageSizeBasis, t.StageRequiredBytes, t.QueuePriority, mtJSON, t.AudioID, t.DirectBufferTier)
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskV8SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf, t.DeliveryMode, t.StageStatus, t.StageExpiresAt, t.StageBytes, t.OwnerSession, t.StageSpaceStatus, t.StageSizeBasis, t.StageRequiredBytes, t.QueuePriority, mtJSON)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskV7SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf, t.DeliveryMode, t.StageStatus, t.StageExpiresAt, t.StageBytes, t.OwnerSession, t.StageSpaceStatus, t.StageSizeBasis, t.StageRequiredBytes, t.QueuePriority)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskV6SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf, t.DeliveryMode, t.StageStatus, t.StageExpiresAt, t.StageBytes, t.OwnerSession, t.StageSpaceStatus, t.StageSizeBasis, t.StageRequiredBytes)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskV5SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf, t.DeliveryMode, t.StageStatus, t.StageExpiresAt, t.StageBytes, t.OwnerSession)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskV4SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf, t.DeliveryMode, t.StageStatus, t.StageExpiresAt, t.StageBytes)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskV3SQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight, t.Epid, t.VideoCodec, t.AudioCodec, t.RetryOf)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskSQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType, t.OutputExt, t.StreamInfo, t.ErrorMessage, inc, t.DanmakuStatus, t.DanmakuCount, t.VideoWidth, t.VideoHeight)
	}
	if err != nil && strings.Contains(err.Error(), "no column") {
		result, err = db.Exec(insertTaskLegacySQL, t.Bvid, t.Cid, t.Format, t.Title, t.Owner, t.Cover, t.Status, t.Folder, t.Duration, t.DownloadType)
	}
	if err != nil {
		return err
	}
	t.ID, err = result.LastInsertId()
	t.CreateAt = time.Now()
	return err
}
func (t *Task) Create(db *sql.DB) error { return t.insert(db) }
func CreateBatch(db *sql.DB, tasks []*Task) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range tasks {
		if err := t.insert(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func GetVideoURL(medias []bilibili.Media, format common.MediaFormat) (string, error) {
	for _, code := range []int{12, 7, 13} {
		for _, item := range medias {
			if item.ID == format && item.Codecid == code && item.BaseURL != "" {
				return item.BaseURL, nil
			}
		}
	}
	for _, item := range medias {
		if item.ID == format && item.BaseURL != "" {
			return item.BaseURL, nil
		}
	}
	return "", errors.New("未找到对应视频分辨率格式")
}

func GetAudioURL(dash *bilibili.Dash) string {
	if dash == nil {
		return ""
	}
	if dash.Flac != nil && dash.Flac.Audio != nil && dash.Flac.Audio.BaseURL != "" {
		return dash.Flac.Audio.BaseURL
	}
	if dash.Dolby != nil {
		for _, item := range dash.Dolby.Audio {
			if item.BaseURL != "" {
				return item.BaseURL
			}
		}
	}
	var maxAudioID common.MediaFormat
	var audioURL string
	for _, item := range dash.Audio {
		if item.BaseURL != "" && item.ID > maxAudioID {
			maxAudioID = item.ID
			audioURL = item.BaseURL
		}
	}
	return audioURL
}

func taskSelectColumns(schemaVersion int) string {
	switch schemaVersion {
	case 9:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		COALESCE(delivery_mode,''), COALESCE(stage_status,''), COALESCE(stage_expires_at,''), COALESCE(stage_bytes,0),
		COALESCE(owner_session,''), COALESCE(stage_space_status,''), COALESCE(stage_size_basis,''), COALESCE(stage_required_bytes,0),
		COALESCE(queue_priority,0), COALESCE(multi_track_json,''), COALESCE(audio_id,0), COALESCE(direct_buffer_tier,''), create_at`
	case 8:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		COALESCE(delivery_mode,''), COALESCE(stage_status,''), COALESCE(stage_expires_at,''), COALESCE(stage_bytes,0),
		COALESCE(owner_session,''), COALESCE(stage_space_status,''), COALESCE(stage_size_basis,''), COALESCE(stage_required_bytes,0),
		COALESCE(queue_priority,0), COALESCE(multi_track_json,''), create_at`
	case 7:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		COALESCE(delivery_mode,''), COALESCE(stage_status,''), COALESCE(stage_expires_at,''), COALESCE(stage_bytes,0),
		COALESCE(owner_session,''), COALESCE(stage_space_status,''), COALESCE(stage_size_basis,''), COALESCE(stage_required_bytes,0),
		COALESCE(queue_priority,0), create_at`
	case 6:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		COALESCE(delivery_mode,''), COALESCE(stage_status,''), COALESCE(stage_expires_at,''), COALESCE(stage_bytes,0),
		COALESCE(owner_session,''), COALESCE(stage_space_status,''), COALESCE(stage_size_basis,''), COALESCE(stage_required_bytes,0), create_at`
	case 5:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		COALESCE(delivery_mode,''), COALESCE(stage_status,''), COALESCE(stage_expires_at,''), COALESCE(stage_bytes,0),
		COALESCE(owner_session,''), create_at`
	case 4:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		COALESCE(delivery_mode,''), COALESCE(stage_status,''), COALESCE(stage_expires_at,''), COALESCE(stage_bytes,0),
		create_at`
	case 3:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		COALESCE(epid,0), COALESCE(video_codec,''), COALESCE(audio_codec,''), COALESCE(retry_of,0),
		create_at`
	case 2:
		return `id, bvid, cid, format, title,
		owner, cover, status, folder, duration, download_type,
		COALESCE(output_ext,''), COALESCE(stream_info,''), COALESCE(error_message,''),
		COALESCE(include_danmaku,0), COALESCE(danmaku_status,''), COALESCE(danmaku_count,0),
		COALESCE(video_width,0), COALESCE(video_height,0),
		create_at`
	default:
		return `"id", "bvid", "cid", "format", "title",
		"owner", "cover", "status", "folder", "duration", "download_type", "create_at"`
	}
}

func scanTaskScanner(row interface{ Scan(...any) error }, schemaVersion int) (TaskInDB, error) {
	task := TaskInDB{}
	createAt := ""
	var inc int
	var err error
	switch schemaVersion {
	case 9:
		var mtJSON string
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&task.DeliveryMode, &task.StageStatus, &task.StageExpiresAt, &task.StageBytes,
			&task.OwnerSession, &task.StageSpaceStatus, &task.StageSizeBasis, &task.StageRequiredBytes,
			&task.QueuePriority, &mtJSON, &task.AudioID, &task.DirectBufferTier, &createAt,
		)
		task.IncludeDanmaku = inc != 0
		if err == nil && strings.TrimSpace(mtJSON) != "" {
			var spec MultiTrackSpec
			if jerr := json.Unmarshal([]byte(mtJSON), &spec); jerr == nil && len(spec.Tracks) > 0 {
				task.MultiTrack = &spec
			}
		}
	case 8:
		var mtJSON string
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&task.DeliveryMode, &task.StageStatus, &task.StageExpiresAt, &task.StageBytes,
			&task.OwnerSession, &task.StageSpaceStatus, &task.StageSizeBasis, &task.StageRequiredBytes,
			&task.QueuePriority, &mtJSON, &createAt,
		)
		task.IncludeDanmaku = inc != 0
		if err == nil && strings.TrimSpace(mtJSON) != "" {
			var spec MultiTrackSpec
			if jerr := json.Unmarshal([]byte(mtJSON), &spec); jerr == nil && len(spec.Tracks) > 0 {
				task.MultiTrack = &spec
			}
		}
	case 7:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&task.DeliveryMode, &task.StageStatus, &task.StageExpiresAt, &task.StageBytes,
			&task.OwnerSession, &task.StageSpaceStatus, &task.StageSizeBasis, &task.StageRequiredBytes,
			&task.QueuePriority, &createAt,
		)
		task.IncludeDanmaku = inc != 0
	case 6:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&task.DeliveryMode, &task.StageStatus, &task.StageExpiresAt, &task.StageBytes,
			&task.OwnerSession, &task.StageSpaceStatus, &task.StageSizeBasis, &task.StageRequiredBytes, &createAt,
		)
		task.IncludeDanmaku = inc != 0
	case 5:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&task.DeliveryMode, &task.StageStatus, &task.StageExpiresAt, &task.StageBytes,
			&task.OwnerSession, &createAt,
		)
		task.IncludeDanmaku = inc != 0
	case 4:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&task.DeliveryMode, &task.StageStatus, &task.StageExpiresAt, &task.StageBytes,
			&createAt,
		)
		task.IncludeDanmaku = inc != 0
	case 3:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&task.Epid, &task.VideoCodec, &task.AudioCodec, &task.RetryOf,
			&createAt,
		)
		task.IncludeDanmaku = inc != 0
	case 2:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType,
			&task.OutputExt, &task.StreamInfo, &task.ErrorMessage,
			&inc, &task.DanmakuStatus, &task.DanmakuCount, &task.VideoWidth, &task.VideoHeight,
			&createAt,
		)
		task.IncludeDanmaku = inc != 0
	default:
		err = row.Scan(
			&task.ID, &task.Bvid, &task.Cid, &task.Format, &task.Title,
			&task.Owner, &task.Cover, &task.Status, &task.Folder, &task.Duration, &task.DownloadType, &createAt,
		)
	}
	if err != nil {
		return task, err
	}
	task.CreateAt, err = time.Parse("2006-01-02 15:04:05", createAt)
	return task, err
}

func GetTaskList(db *sql.DB, page int, pageSize int) ([]TaskInDB, error) {
	tasks := []TaskInDB{}
	var rows *sql.Rows
	var err error
	schemaVersion := 9
	for schemaVersion = 9; schemaVersion >= 1; schemaVersion-- {
		rows, err = db.Query(`SELECT `+taskSelectColumns(schemaVersion)+` FROM task ORDER BY id DESC LIMIT ?, ?`,
			page*pageSize, pageSize,
		)
		if err == nil || !strings.Contains(err.Error(), "no such column") {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		task, scanErr := scanTaskScanner(rows, schemaVersion)
		if scanErr != nil {
			return nil, scanErr
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func GetTaskListByOwner(db *sql.DB, ownerSession string, page int, pageSize int) ([]TaskInDB, error) {
	tasks := []TaskInDB{}
	var rows *sql.Rows
	var err error
	schemaVersion := 9
	for schemaVersion = 9; schemaVersion >= 5; schemaVersion-- {
		rows, err = db.Query(`SELECT `+taskSelectColumns(schemaVersion)+` FROM task WHERE COALESCE(owner_session,'') = ? ORDER BY id DESC LIMIT ?, ?`,
			ownerSession, page*pageSize, pageSize,
		)
		if err == nil || !strings.Contains(err.Error(), "no such column") {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		t, scanErr := scanTaskScanner(rows, schemaVersion)
		if scanErr != nil {
			return nil, scanErr
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func DeleteTask(db *sql.DB, taskID int) error {
	_, err := db.Exec(`DELETE FROM "task" WHERE "id" = ?`, taskID)
	return err
}

func GetTask(db *sql.DB, taskID int) (*TaskInDB, error) {
	var lastErr error
	for schemaVersion := 9; schemaVersion >= 1; schemaVersion-- {
		task, err := scanTaskScanner(db.QueryRow(`SELECT `+taskSelectColumns(schemaVersion)+` FROM task WHERE id = ?`, taskID), schemaVersion)
		if err == nil {
			return &task, nil
		}
		lastErr = err
		if !strings.Contains(err.Error(), "no such column") {
			return nil, err
		}
	}
	return nil, lastErr
}

type RetryCheckResult int

const (
	RetryAllowed RetryCheckResult = iota
	RetrySkipDuplicate
	RetrySkipNonError
)

type RetryCheckDetail struct {
	Result            RetryCheckResult
	Reason            string // allowed | existing_retry | existing_active | existing_done | non_error | not_found | owner_mismatch
	TargetTaskID      int64
	TargetStatus      string
	TargetStageStatus string
}

// CheckRetryDetail ensures only failed ("error") tasks owned by the caller are retried
// and returns the real server-side follow-up target without leaking cross-session tasks.
func CheckRetryDetail(db *sql.DB, item TaskInDB, ownerSession string, restrictOwner bool) (RetryCheckDetail, error) {
	if item.RetryOf <= 0 {
		return RetryCheckDetail{Result: RetryAllowed, Reason: "allowed"}, nil
	}
	src, err := GetTask(db, int(item.RetryOf))
	if err == sql.ErrNoRows {
		return RetryCheckDetail{Result: RetrySkipNonError, Reason: "not_found"}, nil
	}
	if err != nil {
		return RetryCheckDetail{Result: RetrySkipNonError, Reason: "non_error"}, err
	}
	if restrictOwner && src.OwnerSession != ownerSession {
		return RetryCheckDetail{Result: RetrySkipNonError, Reason: "owner_mismatch"}, nil
	}
	if src.Status != "error" {
		return RetryCheckDetail{Result: RetrySkipNonError, Reason: "non_error", TargetStatus: string(src.Status)}, nil
	}

	var childID int64
	var childStatus, childStageStatus string
	if restrictOwner {
		err = db.QueryRow(`SELECT id, status, COALESCE(stage_status, '') FROM task WHERE retry_of = ? AND owner_session = ? ORDER BY id DESC LIMIT 1`, item.RetryOf, ownerSession).Scan(&childID, &childStatus, &childStageStatus)
		if err != nil && strings.Contains(err.Error(), "no such column") {
			err = db.QueryRow(`SELECT id, status, '' FROM task WHERE retry_of = ? AND owner_session = ? ORDER BY id DESC LIMIT 1`, item.RetryOf, ownerSession).Scan(&childID, &childStatus, &childStageStatus)
		}
	} else {
		err = db.QueryRow(`SELECT id, status, COALESCE(stage_status, '') FROM task WHERE retry_of = ? ORDER BY id DESC LIMIT 1`, item.RetryOf).Scan(&childID, &childStatus, &childStageStatus)
		if err != nil && strings.Contains(err.Error(), "no such column") {
			err = db.QueryRow(`SELECT id, status, '' FROM task WHERE retry_of = ? ORDER BY id DESC LIMIT 1`, item.RetryOf).Scan(&childID, &childStatus, &childStageStatus)
		}
	}
	if err == nil && childID > 0 {
		if liveSt, liveStage, ok := overlayLiveTaskState(childID, ownerSession, restrictOwner); ok {
			childStatus = liveSt
			if liveStage != "" {
				childStageStatus = liveStage
			}
		}
		return RetryCheckDetail{
			Result:            RetrySkipDuplicate,
			Reason:            "existing_retry",
			TargetTaskID:      childID,
			TargetStatus:      childStatus,
			TargetStageStatus: childStageStatus,
		}, nil
	}
	if err != nil && err != sql.ErrNoRows && !strings.Contains(err.Error(), "no such column") {
		return RetryCheckDetail{Result: RetrySkipDuplicate, Reason: "existing_retry"}, err
	}

	key := item.RetryKey()
	if actID, actSt, actStage, ok := FindActiveRetryKey(key, ownerSession, restrictOwner); ok {
		return RetryCheckDetail{
			Result:            RetrySkipDuplicate,
			Reason:            "existing_active",
			TargetTaskID:      actID,
			TargetStatus:      actSt,
			TargetStageStatus: actStage,
		}, nil
	}

	var rows *sql.Rows
	if restrictOwner {
		rows, err = db.Query(`SELECT id, status, COALESCE(stage_status,''), bvid, cid, format, download_type, COALESCE(output_ext,''), COALESCE(include_danmaku,0) FROM task WHERE bvid = ? AND cid = ? AND format = ? AND owner_session = ? AND status IN ('waiting', 'running', 'done') ORDER BY id DESC`,
			item.Bvid, item.Cid, item.Format, ownerSession,
		)
		if err != nil && strings.Contains(err.Error(), "no such column") {
			rows, err = db.Query(`SELECT id, status, '', bvid, cid, format, download_type, '', 0 FROM task WHERE bvid = ? AND cid = ? AND format = ? AND owner_session = ? AND status IN ('waiting', 'running', 'done') ORDER BY id DESC`,
				item.Bvid, item.Cid, item.Format, ownerSession,
			)
		}
	} else {
		rows, err = db.Query(`SELECT id, status, COALESCE(stage_status,''), bvid, cid, format, download_type, COALESCE(output_ext,''), COALESCE(include_danmaku,0) FROM task WHERE bvid = ? AND cid = ? AND format = ? AND status IN ('waiting', 'running', 'done') ORDER BY id DESC`,
			item.Bvid, item.Cid, item.Format,
		)
		if err != nil && strings.Contains(err.Error(), "no such column") {
			rows, err = db.Query(`SELECT id, status, '', bvid, cid, format, download_type, '', 0 FROM task WHERE bvid = ? AND cid = ? AND format = ? AND status IN ('waiting', 'running', 'done') ORDER BY id DESC`,
				item.Bvid, item.Cid, item.Format,
			)
		}
	}
	if err != nil {
		return RetryCheckDetail{Result: RetrySkipDuplicate, Reason: "existing_active"}, err
	}
	defer rows.Close()
	for rows.Next() {
		var cand TaskInDB
		var inc int
		var st string
		if scanErr := rows.Scan(&cand.ID, &st, &cand.StageStatus, &cand.Bvid, &cand.Cid, &cand.Format, &cand.DownloadType, &cand.OutputExt, &inc); scanErr != nil {
			return RetryCheckDetail{Result: RetrySkipDuplicate, Reason: "existing_active"}, scanErr
		}
		cand.IncludeDanmaku = inc != 0
		if cand.RetryKey() == key {
			if liveSt, liveStage, ok := overlayLiveTaskState(cand.ID, ownerSession, restrictOwner); ok {
				st = liveSt
				if liveStage != "" {
					cand.StageStatus = liveStage
				}
			}
			reason := "existing_active"
			if st == "done" {
				reason = "existing_done"
			}
			return RetryCheckDetail{
				Result:            RetrySkipDuplicate,
				Reason:            reason,
				TargetTaskID:      cand.ID,
				TargetStatus:      st,
				TargetStageStatus: cand.StageStatus,
			}, nil
		}
	}
	if err := rows.Err(); err != nil {
		return RetryCheckDetail{Result: RetrySkipDuplicate, Reason: "existing_active"}, err
	}
	return RetryCheckDetail{Result: RetryAllowed, Reason: "allowed"}, nil
}

// CheckRetryAllowed ensures only failed ("error") tasks are retried and prevents duplicate retries.
func CheckRetryAllowed(db *sql.DB, item TaskInDB) (RetryCheckResult, error) {
	detail, err := CheckRetryDetail(db, item, item.OwnerSession, item.OwnerSession != "")
	return detail.Result, err
}

// ApplyRetryFollowups annotates failed tasks in list with their latest same-owner retry child (matched strictly by retry_of).
func ApplyRetryFollowups(db *sql.DB, list []TaskInDB, ownerSession string, restrictOwner bool) {
	if db == nil || len(list) == 0 {
		return
	}
	errorIDs := make([]int64, 0, len(list))
	for i := range list {
		if list[i].Status == "error" && list[i].ID > 0 {
			errorIDs = append(errorIDs, list[i].ID)
		}
	}
	if len(errorIDs) == 0 {
		return
	}
	placeholders := make([]string, len(errorIDs))
	args := make([]any, 0, len(errorIDs)+1)
	for i, id := range errorIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := `SELECT id, retry_of, status, COALESCE(stage_status, '') FROM task WHERE retry_of IN (` + strings.Join(placeholders, ",") + `)`
	if restrictOwner {
		query += ` AND owner_session = ?`
		args = append(args, ownerSession)
	}
	query += ` ORDER BY id ASC`
	rows, err := db.Query(query, args...)
	if err != nil && strings.Contains(err.Error(), "no such column") {
		fallback := `SELECT id, retry_of, status, '' FROM task WHERE retry_of IN (` + strings.Join(placeholders, ",") + `)`
		if restrictOwner {
			fallback += ` AND owner_session = ?`
		}
		fallback += ` ORDER BY id ASC`
		rows, err = db.Query(fallback, args...)
	}
	if err != nil {
		return
	}
	defer rows.Close()
	type followup struct {
		id          int64
		status      string
		stageStatus string
	}
	latest := make(map[int64]followup, len(errorIDs))
	for rows.Next() {
		var id, retryOf int64
		var st, stageSt string
		if scanErr := rows.Scan(&id, &retryOf, &st, &stageSt); scanErr != nil {
			continue
		}
		if liveSt, liveStage, ok := overlayLiveTaskState(id, ownerSession, restrictOwner); ok {
			st = liveSt
			if liveStage != "" {
				stageSt = liveStage
			}
		}
		latest[retryOf] = followup{id: id, status: st, stageStatus: stageSt}
	}
	for i := range list {
		if f, ok := latest[list[i].ID]; ok {
			list[i].RetryChildID = f.id
			list[i].RetryChildStatus = f.status
			list[i].RetryChildStageStatus = f.stageStatus
		}
	}
}

func UpdateStageState(db *sql.DB, taskID int64, stageStatus string, stageBytes int64, stageExpiresAt string, errMsg string) error {
	safeErrMsg := sanitizePersistenceMessage(errMsg)
	var err error
	if stageExpiresAt != "" {
		err = execSingleTaskRowUpdate(db,
			`UPDATE task SET stage_status = ?, stage_bytes = ?, stage_expires_at = ?, error_message = ? WHERE id = ?`,
			stageStatus, stageBytes, stageExpiresAt, safeErrMsg, taskID,
		)
	} else {
		err = execSingleTaskRowUpdate(db,
			`UPDATE task SET stage_status = ?, stage_bytes = ?, error_message = ? WHERE id = ?`,
			stageStatus, stageBytes, safeErrMsg, taskID,
		)
	}
	if isMissingColumnError(err) {
		return ensureTaskRowExists(db, taskID)
	}
	return err
}

func UpdateQueuePriority(db *sql.DB, taskID int64, priority int64) error {
	err := execSingleTaskRowUpdate(db, `UPDATE task SET queue_priority = ? WHERE id = ?`, priority, taskID)
	if isMissingColumnError(err) {
		return ensureTaskRowExists(db, taskID)
	}
	return err
}

func UpdateStageSpaceStatus(db *sql.DB, taskID int64, spaceStatus, sizeBasis string) error {
	err := execSingleTaskRowUpdate(db,
		`UPDATE task SET stage_space_status = ?, stage_size_basis = ? WHERE id = ?`,
		spaceStatus, sizeBasis, taskID,
	)
	if isMissingColumnError(err) {
		return ensureTaskRowExists(db, taskID)
	}
	return err
}

func UpdateTaskStatusAndStage(db *sql.DB, taskID int64, status TaskStatus, stageStatus string, stageBytes int64, errMsg string) error {
	safeErrMsg := sanitizePersistenceMessage(errMsg)
	err := execSingleTaskRowUpdate(db,
		`UPDATE task SET status = ?, stage_status = ?, stage_bytes = ?, error_message = ? WHERE id = ?`,
		status, stageStatus, stageBytes, safeErrMsg, taskID,
	)
	if isMissingColumnError(err) {
		err = execSingleTaskRowUpdate(db,
			`UPDATE task SET status = ?, error_message = ? WHERE id = ?`,
			status, safeErrMsg, taskID,
		)
	}
	return err
}
