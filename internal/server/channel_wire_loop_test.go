package server

import (
	"testing"
	"time"

	"github.com/developers-homelab/qalum/internal/server/routing"
)

func TestNewChannelWireLoopCarriesItsDependencies(t *testing.T) {
	prefixes := routing.NewPrefixAllocator(nil, time.Minute, false)
	channels := routing.NewChannelMux()
	l := NewChannelWireLoop(prefixes, channels, quietLogger())
	if l.Prefixes != prefixes || l.Channels != channels {
		t.Fatal("NewChannelWireLoop dropped a dependency")
	}
}
