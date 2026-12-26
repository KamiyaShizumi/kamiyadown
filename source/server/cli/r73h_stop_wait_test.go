package cli

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"kamiyadown/service"
)

func TestR73HServerStopWaitsForLockReleaseAndPortClose_RealBinary(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R72_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R72_E2E=1 to run real binary E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	if serverExe == "" || cliExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE")
	}

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	port := pickFreePort(t)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	serverURL := "http://" + addr

	startCmd := func() *exec.Cmd {
		cmd := exec.Command(serverExe,
			"--headless",
			"--data-dir="+dataDir,
			"--port="+fmt.Sprintf("%d", port),
		)
		cmd.Dir = filepath.Dir(serverExe)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start server: %v", err)
		}
		return cmd
	}

	waitHealth := func() {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			env, _, _, code := runCLIExe(t, cliExe, "", "--data-dir", dataDir, "--server", serverURL, "server", "status")
			if code == 0 && env.OK {
				var m map[string]any
				_ = env.Data
				_ = m
				if running, ok := env.Data.(map[string]any)["running"].(bool); ok && running {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("server did not become healthy at %s", serverURL)
	}

	p1 := startCmd()
	defer func() { _ = p1.Process.Kill(); _, _ = p1.Process.Wait() }()
	waitHealth()

	// Issue stop --yes and verify zero-sleep immediate lock release, lock file removal, and port closure.
	env, out, errOut, code := runCLIExe(t, cliExe, "", "--data-dir", dataDir, "--server", serverURL, "server", "stop", "--yes")
	if code != 0 || !env.OK {
		t.Fatalf("server stop failed: code=%d stdout=%s stderr=%s", code, out, errOut)
	}

	mutexPath := filepath.Join(dataDir, "service.mutex")
	lockPath := filepath.Join(dataDir, "backend.lock.json")

	fl, acquired, lerr := service.TryAcquireFileLock(mutexPath)
	if lerr != nil {
		t.Fatalf("TryAcquireFileLock error immediately after stop: %v", lerr)
	}
	if !acquired {
		t.Fatalf("service.mutex still held immediately after kdown server stop --yes returned exit 0")
	}
	_ = fl.Release()

	if _, statErr := os.Lstat(lockPath); !os.IsNotExist(statErr) {
		t.Fatalf("backend.lock.json still exists immediately after stop (err=%v)", statErr)
	}

	if conn, dialErr := net.DialTimeout("tcp", addr, 150*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("TCP port %s still accepting connections immediately after stop", addr)
	}

	_, _ = p1.Process.Wait()

	// Verify immediate restart on the exact same dataDir and port succeeds without lock conflict.
	p2 := startCmd()
	defer func() { _ = p2.Process.Kill(); _, _ = p2.Process.Wait() }()
	waitHealth()

	env2, out2, errOut2, code2 := runCLIExe(t, cliExe, "", "--data-dir", dataDir, "--server", serverURL, "server", "stop", "--yes")
	if code2 != 0 || !env2.OK {
		t.Fatalf("second server stop failed: code=%d stdout=%s stderr=%s", code2, out2, errOut2)
	}
	_, _ = p2.Process.Wait()
}
