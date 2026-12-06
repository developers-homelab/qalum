package interactive

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/cli/config"
)

func TestResolutionOrderFlagOverridesAll(t *testing.T) {
	// CD-030: --no-interactive (flag false) beats env + config + TTY.
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	s := config.DefaultState()
	if got := FromFlagEnvConfigTTY("false", s, true); got != ModeDisabled {
		t.Fatalf("flag false with TTY = %v, want Disabled", got)
	}
	if got := FromFlagEnvConfigTTY("true", s, false); got != ModeEnabled {
		t.Fatalf("flag true with non-TTY = %v, want Enabled", got)
	}
}

func TestResolutionEnvBeatsConfigAndTTY(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "1")
	s := config.DefaultState()
	if got := FromFlagEnvConfigTTY("", s, true); got != ModeDisabled {
		t.Fatalf("env=1 with TTY = %v, want Disabled", got)
	}
}

func TestResolutionNonTTYAutoDisables(t *testing.T) {
	// CD-030 step 4: stdin not a TTY disables prompts automatically — CI,
	// pipes, cron are covered without the script author knowing the option.
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	s := config.DefaultState()
	if got := FromFlagEnvConfigTTY("", s, false); got != ModeDisabled {
		t.Fatalf("non-TTY = %v, want Disabled", got)
	}
}

func TestResolutionDefaultsEnabled(t *testing.T) {
	t.Setenv("QALUM_NO_INTERACTIVE", "")
	s := config.DefaultState()
	if got := FromFlagEnvConfigTTY("", s, true); got != ModeEnabled {
		t.Fatalf("TTY+no env+no flag = %v, want Enabled", got)
	}
}

func TestMissingInputErrorHasHint(t *testing.T) {
	e := &MissingInputFatalError{What: "--service-port", Hint: "qalum config connection add demo --app demo --service-port <port>"}
	if e.Error() == "" {
		t.Fatal("empty error")
	}
}

func TestDestructiveErrorIsReadable(t *testing.T) {
	e := &DestructiveWithoutForceError{What: "connection remove"}
	if e.Error() == "" {
		t.Fatal("empty error")
	}
}
