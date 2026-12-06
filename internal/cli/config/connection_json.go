package config

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// AutoPort is the value of servicePort that asks for the port to be found
// rather than given (CD-094).
const AutoPort = "auto"

// connectionFields is ConnectionEntry without its JSON methods, so the methods
// below can encode the ordinary fields without calling themselves.
type connectionFields ConnectionEntry

// MarshalJSON writes servicePort as "auto" for an automatic port and as the
// number otherwise.
func (c ConnectionEntry) MarshalJSON() ([]byte, error) {
	var port any = c.ServicePort
	if c.ServiceAuto {
		port = AutoPort
	}
	// The outer servicePort is shallower than the embedded one, and
	// encoding/json lets the shallower field win.
	return json.Marshal(struct {
		connectionFields
		ServicePort any `json:"servicePort"`
	}{connectionFields(c), port})
}

// UnmarshalJSON reads servicePort as a number or as "auto". Any other string
// is refused rather than read as 0: a port that silently became "none" would
// open a tunnel to nothing, or let a typo of "auto" pass as a fixed port.
func (c *ConnectionEntry) UnmarshalJSON(b []byte) error {
	var in struct {
		connectionFields
		ServicePort json.RawMessage `json:"servicePort"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*c = ConnectionEntry(in.connectionFields)
	c.ServicePort, c.ServiceAuto = 0, false
	raw := bytes.TrimSpace(in.ServicePort)
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
	case raw[0] == '"':
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		if s != AutoPort {
			return fmt.Errorf("servicePort %q: want a port number or %q", s, AutoPort)
		}
		c.ServiceAuto = true
	default:
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return fmt.Errorf("servicePort %s: want a port number or %q", raw, AutoPort)
		}
		c.ServicePort = n
	}
	return nil
}
