package commands

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/daemon"
)

// 0.8.0 removed the line-protocol stop that 0.7.0 kept for the upgrade
// (ROADMAP 0.8.0 B). A daemon from 0.6.0 or earlier can no longer be stopped by
// `daemon stop` or `daemon restart`, so pointing the user at them would send
// them round in a circle: the hint says to end the process by hand.

func TestALegacyDaemonIsToBeEndedByHandNotRestarted(t *testing.T) {
	err := daemonBusyError(fmt.Errorf("dial: %w", daemon.ErrLegacyDaemon), "sock")
	var ee exitErr
	if !errors.As(err, &ee) {
		t.Fatalf("daemonBusyError = %T %v, want an exitErr", err, err)
	}
	if !strings.Contains(ee.msg, tr("hint.endLegacyDaemon")) {
		t.Errorf("message %q does not tell the user to end the process by hand", ee.msg)
	}
	if strings.Contains(ee.msg, tr("hint.restartDaemon")) {
		t.Errorf("message %q still offers qalum daemon restart, which cannot stop it", ee.msg)
	}
}

func TestADaemonOfAnotherAPIVersionIsStillRestarted(t *testing.T) {
	// A 0.7.0-or-later daemon speaks the API, so restart still replaces it.
	err := daemonBusyError(&daemon.VersionError{DaemonMin: "1.0", DaemonMax: "1.0", ClientMin: "2.0", ClientMax: "2.0"}, "sock")
	var ee exitErr
	if !errors.As(err, &ee) {
		t.Fatalf("daemonBusyError = %T %v, want an exitErr", err, err)
	}
	if !strings.Contains(ee.msg, tr("hint.restartDaemon")) {
		t.Errorf("message %q does not offer qalum daemon restart", ee.msg)
	}
}
