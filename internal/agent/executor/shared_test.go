package executor

import (
	"strings"
	"testing"

	"github.com/DragonDrew/ddum/internal/protocol"
)

func sharedPlan(key, tag string) servicePlan {
	return servicePlan{change: protocol.ServiceChange{IdentityKey: key}, desiredTag: tag,
		edit: &edit{file: "/stacks/immich/.env", variable: "IMMICH_VERSION", newValue: tag}}
}

// Services sharing IMMICH_VERSION change only together, to one tag.
func TestSharedTagSourcesChangeTogether(t *testing.T) {
	classes := map[string]protocol.TagChange{
		"server": {Supported: true, Source: "env_file", Variable: "IMMICH_VERSION", SharedWith: []string{"ml"}},
		"ml":     {Supported: true, Source: "env_file", Variable: "IMMICH_VERSION", SharedWith: []string{"server"}},
	}
	err := sharedTogether([]servicePlan{sharedPlan("server", "v1.141.0")}, classes)
	if err == nil || !strings.Contains(err.Error(), "IMMICH_VERSION, which ml shares") {
		t.Fatalf("one alone: %v", err)
	}
	if err := sharedTogether([]servicePlan{sharedPlan("server", "v1.141.0"), sharedPlan("ml", "v1.140.9")}, classes); err == nil {
		t.Fatal("two tags for one variable")
	}
	both := []servicePlan{sharedPlan("server", "v1.141.0"), sharedPlan("ml", "v1.141.0")}
	if err := sharedTogether(both, classes); err != nil {
		t.Fatalf("together: %v", err)
	}
	if both[0].edit.where() != both[1].edit.where() {
		t.Error("the shared variable is two places, so it would be edited twice")
	}
}
