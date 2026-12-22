//go:build !kamiyadown_qa

package main

import (
	"flag"
	"testing"

	"kamiyadown/lan"
)

func TestReleaseBuildDisablesSimulateFreeBytesFlag(t *testing.T) {
	if flag.Lookup("simulate-free-bytes") != nil {
		t.Fatal("release build must not expose --simulate-free-bytes")
	}
	free, err := lan.QueryDiskFreeSpace(t.TempDir())
	if err != nil {
		t.Fatalf("expected real OS disk free space query to succeed, got %v", err)
	}
	if free <= 0 {
		t.Fatalf("expected positive real OS disk free space, got %d", free)
	}
}
