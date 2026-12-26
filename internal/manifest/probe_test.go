package manifest

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// writeScript writes an executable /bin/sh script and returns its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "llama-fake")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func probeWithin(t *testing.T, timeout time.Duration, p ExecProber, path string, args ...string) ProbeResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return p.Probe(ctx, path, args)
}

func TestExecProber_CapturesBothStreamsAndExitCode(t *testing.T) {
	path := writeScript(t, `echo "out $1"; echo "err" >&2; exit 0`)
	r := probeWithin(t, 5*time.Second, ExecProber{}, path, "--help")
	if r.Err != nil || r.TimedOut || r.ExitCode != 0 {
		t.Fatalf("result = %+v", r)
	}
	if r.Stdout != "out --help\n" || r.Stderr != "err\n" {
		t.Fatalf("stdout=%q stderr=%q", r.Stdout, r.Stderr)
	}
}

func TestExecProber_NonZeroExit(t *testing.T) {
	path := writeScript(t, `echo "error: invalid argument: --help" >&2; exit 3`)
	r := probeWithin(t, 5*time.Second, ExecProber{}, path, "--help")
	if r.TimedOut || r.ExitCode != 3 {
		t.Fatalf("result = %+v, want exit 3 and no timeout", r)
	}
	if !strings.Contains(r.Stderr, "invalid argument") {
		t.Fatalf("stderr = %q", r.Stderr)
	}
}

func TestExecProber_MissingExecutable(t *testing.T) {
	r := probeWithin(t, 5*time.Second, ExecProber{}, filepath.Join(t.TempDir(), "nope"))
	if r.Err == nil || r.TimedOut {
		t.Fatalf("result = %+v, want start error", r)
	}
}

func TestExecProber_HangIsKilledAndReportedAsTimeout(t *testing.T) {
	// The background sleep inherits stdout, so without a process-group kill
	// and WaitDelay the probe would block on the pipe for 30s.
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	path := writeScript(t, `sleep 30 & echo $! > "`+pidFile+`"; sleep 30`)
	start := time.Now()
	r := probeWithin(t, 300*time.Millisecond, ExecProber{}, path, "--help")
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("probe took %s; the hang was not killed promptly", elapsed)
	}
	if !r.TimedOut || r.ExitCode != -1 {
		t.Fatalf("result = %+v, want TimedOut with exit -1", r)
	}
	pid, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	// The background child must have been killed with the process group.
	n, err := strconv.Atoi(strings.TrimSpace(string(pid)))
	if err != nil {
		t.Fatal(err)
	}
	// Poll: once killed, the orphan still has to be reaped by init.
	for deadline := time.Now().Add(3 * time.Second); syscall.Kill(n, 0) == nil; {
		if time.Now().After(deadline) {
			_ = syscall.Kill(n, syscall.SIGKILL)
			t.Fatalf("background child %d survived the timeout", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExecProber_CapsOutput(t *testing.T) {
	path := writeScript(t, `i=0; while [ $i -lt 2000 ]; do echo "0123456789012345678901234567890123456789"; i=$((i+1)); done`)
	r := probeWithin(t, 10*time.Second, ExecProber{MaxOutput: 1000}, path)
	if r.ExitCode != 0 || r.TimedOut {
		t.Fatalf("result = %+v", r)
	}
	if len(r.Stdout) != 1000 || !r.Truncated {
		t.Fatalf("len(stdout)=%d truncated=%v, want 1000 and true", len(r.Stdout), r.Truncated)
	}
}

func TestExecProber_RunsOffline(t *testing.T) {
	path := writeScript(t, `echo "offline=$LLAMA_ARG_OFFLINE"`)
	r := probeWithin(t, 5*time.Second, ExecProber{}, path)
	if strings.TrimSpace(r.Stdout) != "offline=1" {
		t.Fatalf("stdout = %q, want LLAMA_ARG_OFFLINE=1 in the probe environment", r.Stdout)
	}
}
