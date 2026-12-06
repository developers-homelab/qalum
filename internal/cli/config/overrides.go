package config

// overrides.go is what `connect <name> --app … --service-port …` changes for
// one run of a saved connection (§3.2): the saved connection is not changed,
// and a setting not given is left as saved. `connect` builds it from the
// flags it was given and the daemon API from `ConnectRequest.overrides`; both
// apply it here, so a run opens the same tunnel whoever asked for it.

// Overrides is one run's changes to a saved connection. A nil field changes
// nothing.
type Overrides struct {
	App              *string
	ServiceHost      *string
	ServicePort      *int
	ServiceProtocol  *string
	ServiceSNI       *string
	ServiceTLSVerify *bool
	// RandomFallback is "accept" or "reject" (CD-009).
	RandomFallback *string
	// Inspect true records this run (CD-100); false changes nothing.
	Inspect bool
}

// Check refuses what no run could use: a port outside 1-65535, a protocol
// other than http or https, a random fallback other than accept or reject.
func (o Overrides) Check() error {
	if o.ServicePort != nil {
		if err := CheckServicePort(*o.ServicePort); err != nil {
			return err
		}
	}
	if o.ServiceProtocol != nil {
		if err := CheckServiceProtocol(*o.ServiceProtocol); err != nil {
			return err
		}
	}
	if o.RandomFallback != nil {
		switch *o.RandomFallback {
		case "accept", "reject":
		default:
			return &ConnectionError{Kind: ConnBadRandomFallback, Value: *o.RandomFallback}
		}
	}
	return nil
}

// Override is c with o applied. A port given is this run's port (CD-094): an
// automatic one is not looked for, and what only narrows an automatic port no
// longer applies.
func (c ConnectionEntry) Override(o Overrides) ConnectionEntry {
	if o.App != nil {
		c.App = *o.App
	}
	if o.ServiceHost != nil {
		c.ServiceHost = *o.ServiceHost
	}
	if o.ServicePort != nil {
		c.ServicePort = *o.ServicePort
		c.ServiceAuto = false
		c.ServiceDir, c.ServicePortRange = "", ""
	}
	if o.ServiceProtocol != nil {
		c.ServiceProtocol = *o.ServiceProtocol
	}
	if o.ServiceSNI != nil {
		c.ServiceSNI = *o.ServiceSNI
	}
	if o.ServiceTLSVerify != nil {
		c.ServiceTLSVerify = *o.ServiceTLSVerify
	}
	if o.RandomFallback != nil {
		c.RandomFallback = *o.RandomFallback
	}
	if o.Inspect {
		c.Inspect = true
	}
	return c
}
