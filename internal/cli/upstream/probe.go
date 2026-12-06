package upstream

import (
	"errors"
	"net"
	"time"

	"github.com/developers-homelab/qalum/internal/cli/sockerr"
)

// PortState is what dialling a connection's upstream found (CD-041: a probe,
// no tunnel and no server contact).
type PortState int

const (
	// PortListening: something accepted the connection.
	PortListening PortState = iota
	// PortClosed: the host refused it -- nothing is listening on the port.
	// This alone is "start the local service first" (CD-036 exit 6).
	PortClosed
	// PortUnresolved: the host name does not resolve.
	PortUnresolved
	// PortNoAnswer: no answer in time, or the host or its network cannot be
	// reached. Not demonstrably closed: a LAN host may be briefly away.
	PortNoAnswer
)

func (s PortState) String() string {
	switch s {
	case PortListening:
		return "listening"
	case PortClosed:
		return "closed"
	case PortUnresolved:
		return "unresolved"
	}
	return "no answer"
}

// ProbePort dials addr once and says what it found, with the dial's error
// for anything but PortListening.
//
// `connect`, the daemon's open by name and `doctor` all ask this. Each used to
// dial for itself, and each called every failure but a timeout "nothing is
// listening" -- a name that did not resolve included.
func ProbePort(addr string, timeout time.Duration) (PortState, error) {
	c, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return classifyDial(err), err
	}
	_ = c.Close()
	return PortListening, nil
}

func classifyDial(err error) PortState {
	var dns *net.DNSError
	switch {
	case sockerr.Refused(err):
		return PortClosed
	case errors.As(err, &dns):
		return PortUnresolved
	}
	return PortNoAnswer
}
