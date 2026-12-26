// SPDX-License-Identifier: AGPL-3.0-only
//go:build kamiyadown_qa

package task

import (
	"encoding/json"
	"os"
	"strings"
	"time"
)

type qaMergeHookEvent struct {
	PID        int    `json:"pid"`
	FFmpegPID  int    `json:"ffmpegPid,omitempty"`
	TaskID     int64  `json:"taskId"`
	TempPath   string `json:"tempPath"`
	OutputPath string `json:"outputPath"`
}

func qaWriteMergeEvent(path string, ev qaMergeHookEvent) {
	if strings.TrimSpace(path) == "" {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func qaWaitReleaseFile(releasePath string, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		if strings.TrimSpace(releasePath) != "" {
			if _, err := os.Stat(releasePath); err == nil {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func qaOnMergeFFmpegStarted(taskID int64, ffmpegPID int, tempPath, outputPath string) {
	startedFile := strings.TrimSpace(os.Getenv("KAMIYADOWN_QA_MERGE_STARTED_FILE"))
	if startedFile != "" {
		qaWriteMergeEvent(startedFile, qaMergeHookEvent{
			PID:        os.Getpid(),
			FFmpegPID:  ffmpegPID,
			TaskID:     taskID,
			TempPath:   tempPath,
			OutputPath: outputPath,
		})
	}
	if strings.TrimSpace(os.Getenv("KAMIYADOWN_QA_MERGE_HOLD_PHASE")) == "ffmpeg_started" {
		qaWaitReleaseFile(os.Getenv("KAMIYADOWN_QA_MERGE_HOLD_RELEASE_FILE"), 30*time.Second)
	}
}

func qaOnMergeBeforePromote(taskID int64, tempPath, outputPath string) {
	readyFile := strings.TrimSpace(os.Getenv("KAMIYADOWN_QA_MERGE_HOLD_READY_FILE"))
	phase := strings.TrimSpace(os.Getenv("KAMIYADOWN_QA_MERGE_HOLD_PHASE"))
	if readyFile == "" || (phase != "" && phase != "before_promote") {
		return
	}
	qaWriteMergeEvent(readyFile, qaMergeHookEvent{
		PID:        os.Getpid(),
		TaskID:     taskID,
		TempPath:   tempPath,
		OutputPath: outputPath,
	})
	qaWaitReleaseFile(os.Getenv("KAMIYADOWN_QA_MERGE_HOLD_RELEASE_FILE"), 30*time.Second)
}
