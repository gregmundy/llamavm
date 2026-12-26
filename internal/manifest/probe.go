package manifest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// ProbeResult is the raw outcome of running one executable.
type ProbeResult struct {
	Stdout string
	Stderr string
	// ExitCode is the process exit status, or -1 when it did not exit
	// normally (start failure, signal, timeout).
	ExitCode int
	// TimedOut is true when the context deadline expired before the
	// process finished; the process group was killed.
	TimedOut bool
	// Truncated is true when either stream exceeded the output cap.
	Truncated bool
	// Err is set when the process could not be started or did not exit
	// normally. A clean non-zero exit leaves Err nil.
	Err error
}

// Prober runs an executable with arguments and reports what happened. The
// caller bounds the run with ctx.
type Prober interface {
	Probe(ctx context.Context, path string, args []string) ProbeResult
}

// DefaultMaxOutput caps each captured stream. Real `llama-server --help`
// output is about 65 KiB.
const DefaultMaxOutput = 1 << 20

// ExecProber runs probes as child processes. Each run gets stdin from
// /dev/null, LLAMA_ARG_OFFLINE=1 in its environment (llama.cpp's switch to
// refuse network access), its own process group so a timeout kills any
// children too, and a cap on captured output.
type ExecProber struct {
	// MaxOutput caps each of stdout and stderr; 0 means DefaultMaxOutput.
	MaxOutput int
}

// Probe implements Prober.
func (p ExecProber) Probe(ctx context.Context, path string, args []string) ProbeResult {
	limit := p.MaxOutput
	if limit <= 0 {
		limit = DefaultMaxOutput
	}
	stdout := &capWriter{limit: limit}
	stderr := &capWriter{limit: limit}

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), "LLAMA_ARG_OFFLINE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	// Don't wait forever for pipes held open by a grandchild that escaped
	// the process group.
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	res := ProbeResult{
		Stdout:    string(stdout.buf),
		Stderr:    string(stderr.buf),
		ExitCode:  -1,
		Truncated: stdout.truncated || stderr.truncated,
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.Err = ctx.Err()
		return res
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		res.ExitCode = 0
	case errors.As(err, &exitErr) && exitErr.Exited():
		res.ExitCode = exitErr.ExitCode()
	default:
		res.Err = err
	}
	return res
}

// capWriter keeps the first limit bytes and silently drops the rest, so a
// chatty child never blocks or sees a write error.
type capWriter struct {
	buf       []byte
	limit     int
	truncated bool
}

func (w *capWriter) Write(b []byte) (int, error) {
	room := w.limit - len(w.buf)
	if room < len(b) {
		w.truncated = true
		if room > 0 {
			w.buf = append(w.buf, b[:room]...)
		}
		return len(b), nil
	}
	w.buf = append(w.buf, b...)
	return len(b), nil
}
