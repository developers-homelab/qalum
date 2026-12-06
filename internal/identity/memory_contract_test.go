package identity_test

import (
	"testing"

	"github.com/developers-homelab/qalum/internal/identity"
	"github.com/developers-homelab/qalum/internal/identity/identitytest"
)

func TestTheMemoryChallengeStoreKeepsTheContract(t *testing.T) {
	identitytest.ChallengeStoreContract(t, func(*testing.T) identity.ChallengeStore {
		return identity.NewMemoryChallengeStore()
	})
}

func TestTheMemoryRegistrationStoreKeepsTheContract(t *testing.T) {
	identitytest.RegistrationStoreContract(t, func(*testing.T) identity.DeviceRegistrationStore {
		return identity.NewMemoryRegistrationStore()
	})
}

func TestTheMemoryThrottleKeepsTheContract(t *testing.T) {
	identitytest.LoginThrottleContract(t, func(*testing.T) identity.LoginThrottle {
		return identity.NewMemoryThrottle()
	})
}
