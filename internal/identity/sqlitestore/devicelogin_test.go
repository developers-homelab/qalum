package sqlitestore

import (
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/identity"
)

func TestTheServerStatesThePollInterval(t *testing.T) {
	// The deployment can slow polling down without a client release, which it
	// cannot do if the client picks the interval.
	svc := &identity.DeviceLoginService{}
	if svc.Interval() != identity.DefaultPollInterval {
		t.Errorf("default interval = %v, want %v", svc.Interval(), identity.DefaultPollInterval)
	}
	svc.PollInterval = 7 * time.Second
	if svc.Interval() != 7*time.Second {
		t.Errorf("configured interval = %v, want 7s", svc.Interval())
	}
}
