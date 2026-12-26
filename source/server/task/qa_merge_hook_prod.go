// SPDX-License-Identifier: AGPL-3.0-only
//go:build !kamiyadown_qa

package task

func qaOnMergeFFmpegStarted(taskID int64, ffmpegPID int, tempPath, outputPath string) {}
func qaOnMergeBeforePromote(taskID int64, tempPath, outputPath string)                {}
