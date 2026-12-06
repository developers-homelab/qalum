package plugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"
)

// MetadataTimeout bounds how long a plugin may take to print its metadata. A
// plugin that hangs would otherwise hang `qalum --help` with it. It is
// generous because a single-file .NET executable unpacks itself on first run.
const MetadataTimeout = 10 * time.Second

// metadataTimeout is MetadataTimeout; an integration test shortens it.
var metadataTimeout = MetadataTimeout

// maxMetadata bounds what is read from a plugin's metadata answer.
const maxMetadata = 1 << 20

// ExecMetadata runs path with MetadataCommand, directly (no shell), with no
// stdin and the environment as it is, and returns its stdout. It gives up
// after MetadataTimeout.
func ExecMetadata(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, MetadataCommand)
	// The answer comes through pipes, so the plugin needs no window of its own
	// even when qalum was started without a console.
	cmd.SysProcAttr = metadataSysProcAttr()
	// A plugin that leaves a child holding the pipes must not keep us waiting.
	cmd.WaitDelay = time.Second
	stdout := &capped{max: maxMetadata}
	stderr := &capped{max: 4096}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("no answer within %s", metadataTimeout)
	}
	if err != nil {
		if msg := firstLine(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	if stdout.over {
		return nil, fmt.Errorf("more than %d bytes", maxMetadata)
	}
	return stdout.Bytes(), nil
}

// Run runs the plugin at path with args — the CLI's own arguments, the plugin
// name first — directly, with the given standard streams and the environment
// as it is, and returns its exit code: as it is, or 128 plus the signal that
// ended it. Ctrl-C reaches the plugin from the terminal; qalum only waits
// for it, and passes on a termination signal sent to qalum alone.
func Run(path string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr

	// Caught before the plugin starts, so a Ctrl-C at the wrong moment cannot
	// end qalum and leave the plugin running behind it.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, caughtSignals...)
	defer signal.Stop(sigs)

	if err := cmd.Start(); err != nil {
		return 0, err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-sigs:
				if forwarded(s) {
					_ = cmd.Process.Signal(s)
				}
			case <-done:
				return
			}
		}
	}()
	return exitStatus(cmd.Wait())
}

// exitStatus maps the result of Wait to the code qalum exits with.
func exitStatus(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return exitCode(ee), nil
	}
	return 0, err
}

// capped keeps at most max bytes and remembers whether there were more.
type capped struct {
	bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); len(p) > room {
		c.over = true
		if room > 0 {
			c.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return s
}
