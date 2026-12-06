// Package secret reads the API key a machine is given in QALUM_TOKEN,
// paired with QALUM_HOST (AUTH-004, AUTH-092..095). It is the only token the
// CLI uses: the other tunnel credential, the device key, is a file of its own
// (internal/cli/devicekey), and the CLI stores no token anywhere.
package secret

import "errors"

// ErrNoToken indicates QALUM_TOKEN is not set.
var ErrNoToken = errors.New("secret: QALUM_TOKEN is not set")
