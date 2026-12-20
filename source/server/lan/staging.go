package lan

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kamiyadown/task"
)

func StageDir(downloadFolder string) string {
	return filepath.Join(downloadFolder, ".kamiyadown-staging")
}

func StagingUsage(downloadFolder string) (usedBytes int64, fileCount int, err error) {
	dir := StageDir(downloadFolder)
	info, serr := os.Stat(dir)
	if os.IsNotExist(serr) {
		return 0, 0, nil
	}
	if serr != nil {
		return 0, 0, serr
	}
	if !info.IsDir() {
		return 0, 0, errors.New("暂存目录路径无效")
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		fi, fiErr := d.Info()
		if fiErr == nil && fi.Mode().IsRegular() {
			usedBytes += fi.Size()
			fileCount++
		}
		return nil
	})
	return usedBytes, fileCount, err
}

func CheckStagingQuota(downloadFolder string, maxMB int, reserveBytes int64) error {
	if maxMB <= 0 {
		maxMB = 2048
	}
	used, _, err := StagingUsage(downloadFolder)
	if err != nil {
		return err
	}
	capBytes := int64(maxMB) * 1024 * 1024
	if used >= capBytes || (reserveBytes > 0 && used+reserveBytes > capBytes) {
		return fmt.Errorf("主机暂存已达到磁盘上限（已用 %.1f MB / 上限 %d MB），请清理过期或已领取暂存后再试", float64(used)/(1024*1024), maxMB)
	}
	return nil
}

func CheckedStagedFilePath(record *task.TaskInDB) (string, error) {
	if record == nil || record.EffectiveDeliveryMode() != "staged" {
		return "", errors.New("该任务不是主机暂存模式")
	}
	if record.Status != "done" || record.StageStatus != "ready" {
		return "", errors.New("暂存文件尚未就绪或已清理")
	}
	folder, err := filepath.EvalSymlinks(record.Folder)
	if err != nil {
		return "", err
	}
	path, err := filepath.EvalSymlinks(record.FilePath())
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(folder, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("暂存文件路径越界")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("暂存文件不存在")
	}
	return path, nil
}

func removeTaskFiles(tk *task.TaskInDB) {
	if tk == nil {
		return
	}
	_ = os.Remove(tk.FilePath())
	_ = os.Remove(tk.SidecarDanmakuPath())
}

// CleanupExpired purges expired staged files and marks expired direct/staged claims.
func CleanupExpired(db *sql.DB, now time.Time) (int, error) {
	if db == nil {
		return 0, nil
	}
	nowStr := now.UTC().Format(time.RFC3339)
	cleaned := 0

	rows, err := db.Query(`SELECT id FROM task WHERE delivery_mode = 'staged' AND stage_status = 'ready' AND stage_expires_at != '' AND stage_expires_at <= ?`, nowStr)
	if err == nil {
		var ids []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			if tk, gerr := task.GetTask(db, int(id)); gerr == nil {
				removeTaskFiles(tk)
				_ = task.UpdateStageState(db, id, "expired", 0, "", "暂存文件已超过保留期限并自动清理")
				_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE task_id = ? AND status IN ('active', 'confirmed')`, id)
				cleaned++
			}
		}
	}

	dRows, derr := db.Query(`SELECT id FROM task WHERE delivery_mode = 'direct' AND stage_status = 'awaiting_claim' AND stage_expires_at != '' AND stage_expires_at <= ?`, nowStr)
	if derr == nil {
		var dids []int64
		for dRows.Next() {
			var id int64
			if dRows.Scan(&id) == nil {
				dids = append(dids, id)
			}
		}
		dRows.Close()
		for _, id := range dids {
			_ = task.UpdateTaskStatusAndStage(db, id, "canceled", "expired", 0, "直传领取码已过期")
			_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE task_id = ? AND status IN ('active', 'confirmed')`, id)
			GlobalManager.RemoveDirectSource(id)
			cleaned++
		}
	}

	_, _ = db.Exec(`UPDATE lan_claim SET status = 'expired' WHERE status IN ('active', 'confirmed') AND expires_at != '' AND expires_at <= ?`, nowStr)
	return cleaned, nil
}

func CleanStagedTask(db *sql.DB, taskID int64) error {
	tk, err := task.GetTask(db, int(taskID))
	if err != nil {
		return errors.New("未找到该下载任务")
	}
	if tk.EffectiveDeliveryMode() != "staged" {
		return errors.New("仅主机暂存任务支持清理暂存文件")
	}
	if tk.Status == "running" || tk.Status == "waiting" {
		return errors.New("任务仍在下载或封装中，请先取消后再清理")
	}
	removeTaskFiles(tk)
	if err := task.UpdateStageState(db, taskID, "cleaned", 0, "", ""); err != nil {
		return err
	}
	_, _ = db.Exec(`UPDATE lan_claim SET status = 'revoked', download_token = '' WHERE task_id = ? AND status IN ('active', 'confirmed')`, taskID)
	return nil
}
