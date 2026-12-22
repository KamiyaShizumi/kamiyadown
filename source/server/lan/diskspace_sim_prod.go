//go:build !kamiyadown_qa

package lan

func simulatedFreeSpaceOverride() (int64, bool) {
	return 0, false
}
