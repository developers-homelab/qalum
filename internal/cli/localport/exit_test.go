//go:build integration

package localport

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestHelperLivesASecond is not a test of its own: WaitExit's test runs this
// binary with -test.run selecting only it, as a process that exits on its own
// a moment later. It spawns nothing, so the re-run cannot multiply.
func TestHelperLivesASecond(t *testing.T) {
	if os.Getenv("QALUM_LOCALPORT_HELPER") != "1" {
		t.Skip("helper process only")
	}
	time.Sleep(time.Second)
}

func TestWaitExitSeesAProcessEnd(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperLivesASecond$")
	cmd.Env = append(os.Environ(), "QALUM_LOCALPORT_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := WaitExit(ctx, cmd.Process.Pid)

	select {
	case <-exited:
		t.Fatal("reported gone while it was still running")
	case <-time.After(300 * time.Millisecond):
	}
	waited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(waited) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("exit not seen")
	}
	<-waited
}

func TestWaitExitOnAProcessThatIsNotThereReturnsAtOnce(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-WaitExit(context.Background(), cmd.Process.Pid):
	case <-time.After(2 * time.Second):
		t.Fatal("a finished process was waited on")
	}
}

func TestWaitExitStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	exited := WaitExit(ctx, os.Getpid())
	cancel()
	select {
	case <-exited:
		t.Fatal("this process reported gone")
	case <-time.After(400 * time.Millisecond):
	}
}
