//go:build unix

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
)

func TestWorker_SIGTERMIntegration(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "sigterm.json")
	cmd := exec.Command(os.Args[0], "-test.run=TestWorkerHelperProcess")
	cmd.Env = append(os.Environ(),
		"SONIK_WORKER_HELPER=1",
		"SONIK_HELPER_STORE="+storePath,
	)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe failed: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	if _, err := io.WriteString(stdin, "{\"id\":\"alive\",\"op\":\"ping\"}\n"); err != nil {
		t.Fatalf("write ping failed: %v", err)
	}

	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read ping response failed: %v", err)
	}
	var resp workerResponse
	if err := json.Unmarshal([]byte(line), &resp); err != nil || !resp.OK || resp.ID != "alive" {
		t.Fatalf("unexpected ping response: %q (err=%v)", line, err)
	}

	// Send SIGTERM while stdin stays open; worker must stop reading and exit 0.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("Signal SIGTERM failed: %v", err)
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("expected clean exit 0 after SIGTERM with no failed requests, got %v", err)
	}
	_ = stdin.Close()
}

func TestWorker_SIGTERMWithRealSubprocess(t *testing.T) {
	dir := t.TempDir()
	sleepPIDFile := filepath.Join(dir, "sleep.pid")
	startedFile := filepath.Join(dir, "started")
	audioFile := filepath.Join(dir, "dummy.ogg")
	if err := os.WriteFile(audioFile, []byte("dummy-audio"), 0o644); err != nil {
		t.Fatalf("WriteFile audio failed: %v", err)
	}

	fakeFFmpeg := filepath.Join(dir, "fake-ffmpeg.sh")
	script := fmt.Sprintf("#!/bin/sh\nsleep 60 &\necho $! > %q\ntouch %q\nwait\n", sleepPIDFile, startedFile)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile script failed: %v", err)
	}

	storePath := filepath.Join(dir, "subproc.json")
	cmd := exec.Command(os.Args[0], "-test.run=TestWorkerHelperProcess")
	cmd.Env = append(os.Environ(),
		"SONIK_WORKER_HELPER=1",
		"SONIK_HELPER_STORE="+storePath,
		"SONIK_HELPER_FFMPEG="+fakeFFmpeg,
		"SONIK_HELPER_SHUTDOWN_MS=200",
	)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe failed: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	if _, err := io.WriteString(stdin, fmt.Sprintf(`{"id":"inflight","op":"analyze","file_path":%q}`+"\n", audioFile)); err != nil {
		t.Fatalf("write analyze failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(startedFile); err != nil {
		t.Fatalf("fake ffmpeg did not start in time")
	}

	pidBytes, err := os.ReadFile(sleepPIDFile)
	if err != nil {
		t.Fatalf("failed to read sleep pid: %v", err)
	}
	var sleepPID int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(pidBytes)), "%d", &sleepPID); err != nil {
		t.Fatalf("invalid sleep pid %q: %v", string(pidBytes), err)
	}

	sigStart := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("Signal SIGTERM failed: %v", err)
	}

	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("failed to read response after SIGTERM: %v", err)
	}
	var resp workerResponse
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if resp.OK || resp.ID != "inflight" || resp.Error == nil || resp.Error.Code != serrors.CodeShuttingDown {
		t.Fatalf("expected ERR_SHUTTING_DOWN for killed subprocess, got %+v", resp)
	}

	waitErr := cmd.Wait()
	elapsed := time.Since(sigStart)
	if elapsed >= 2*time.Second {
		t.Fatalf("expected worker exit in < 2s after SIGTERM, took %v", elapsed)
	}
	if waitErr == nil || !strings.Contains(waitErr.Error(), "exit status 1") {
		t.Fatalf("expected exit status 1 when ERR_SHUTTING_DOWN occurred, got %v", waitErr)
	}
	_ = stdin.Close()

	if err := syscall.Kill(sleepPID, 0); err == nil {
		_ = syscall.Kill(sleepPID, syscall.SIGKILL)
		t.Fatalf("grandchild sleep process %d survived shutdown", sleepPID)
	}
}

func TestWorker_DoubleSIGTERMShortCircuitsShutdown(t *testing.T) {
	dir := t.TempDir()
	sleepPIDFile := filepath.Join(dir, "sleep.pid")
	startedFile := filepath.Join(dir, "started")
	audioFile := filepath.Join(dir, "dummy.ogg")
	if err := os.WriteFile(audioFile, []byte("dummy-audio"), 0o644); err != nil {
		t.Fatalf("WriteFile audio failed: %v", err)
	}

	fakeFFmpeg := filepath.Join(dir, "fake-ffmpeg.sh")
	script := fmt.Sprintf("#!/bin/sh\nsleep 60 &\necho $! > %q\ntouch %q\nwait\n", sleepPIDFile, startedFile)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile script failed: %v", err)
	}

	storePath := filepath.Join(dir, "double-sigterm.json")
	cmd := exec.Command(os.Args[0], "-test.run=TestWorkerHelperProcess")
	cmd.Env = append(os.Environ(),
		"SONIK_WORKER_HELPER=1",
		"SONIK_HELPER_STORE="+storePath,
		"SONIK_HELPER_FFMPEG="+fakeFFmpeg,
		"SONIK_HELPER_SHUTDOWN_MS=60000",
	)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe failed: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	if _, err := io.WriteString(stdin, fmt.Sprintf(`{"id":"inflight","op":"analyze","file_path":%q}`+"\n", audioFile)); err != nil {
		t.Fatalf("write analyze failed: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startedFile); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := os.Stat(startedFile); err != nil {
		t.Fatalf("fake ffmpeg did not start in time")
	}

	pidBytes, err := os.ReadFile(sleepPIDFile)
	if err != nil {
		t.Fatalf("failed to read sleep pid: %v", err)
	}
	var sleepPID int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(pidBytes)), "%d", &sleepPID); err != nil {
		t.Fatalf("invalid sleep pid %q: %v", string(pidBytes), err)
	}

	sigStart := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("first SIGTERM failed: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("second SIGTERM failed: %v", err)
	}

	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("failed to read response after double SIGTERM: %v", err)
	}
	var resp workerResponse
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatalf("invalid JSON %q: %v", line, err)
	}
	if resp.OK || resp.ID != "inflight" || resp.Error == nil || resp.Error.Code != serrors.CodeShuttingDown {
		t.Fatalf("expected ERR_SHUTTING_DOWN for killed subprocess, got %+v", resp)
	}

	waitErr := cmd.Wait()
	elapsed := time.Since(sigStart)
	if elapsed >= 2*time.Second {
		t.Fatalf("expected worker exit in < 2s after double SIGTERM, took %v", elapsed)
	}
	if waitErr == nil || !strings.Contains(waitErr.Error(), "exit status 1") {
		t.Fatalf("expected exit status 1 when ERR_SHUTTING_DOWN occurred, got %v", waitErr)
	}
	_ = stdin.Close()

	if err := syscall.Kill(sleepPID, 0); err != syscall.ESRCH {
		if err == nil {
			_ = syscall.Kill(sleepPID, syscall.SIGKILL)
		}
		t.Fatalf("expected ESRCH for sleep process %d after double SIGTERM, got %v", sleepPID, err)
	}
}
