//go:build kamiyadown_qa

package main

import (
	"flag"

	"kamiyadown/lan"
)

var simulateFreeBytes = flag.Int64("simulate-free-bytes", -1, "仅限 kamiyadown_qa 隔离测试构建：模拟主机剩余磁盘字节数（>=0 生效）")

func applyTestFreeSpaceOverride() {
	if *simulateFreeBytes >= 0 {
		lan.SetSimulatedFreeBytes(*simulateFreeBytes)
	}
}
