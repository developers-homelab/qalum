package server_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"

	"github.com/developers-homelab/qalum/internal/server/foundation"
)

func TestServerArchitectureGuardrails(t *testing.T) {
	violations, err := archguard.Check(archguard.Config{
		RootDir:                "../..",
		ModulePath:             "github.com/developers-homelab/qalum",
		AllowRawSQLDirs:        []string{"internal/server/foundation"},
		EnforceModuleContracts: true,
		ModuleRootDirs:         []string{"internal/server/modules"},
		DefinedPermissions:     foundation.DefinedPermissionCodes(),
	})
	if err != nil {
		t.Fatalf("archguard.Check: %v", err)
	}
	for _, v := range violations {
		t.Errorf("archguard violation: %s", v.String())
	}
}
