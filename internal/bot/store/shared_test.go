package store

import (
	"strings"
	"testing"

	"github.com/DragonDrew/ddum/internal/protocol"
)

func sharedUpdate(key, tag string) (Update, Container) {
	tc := &protocol.TagChange{Supported: true, Source: "env_file", Variable: "IMMICH_VERSION"}
	switch key {
	case "server":
		tc.SharedWith = []string{"ml"}
	case "ml":
		tc.SharedWith = []string{"server"}
	}
	return Update{Kind: "version", StackID: "s1", TargetRef: "ghcr.io/immich-app/immich-" + key + ":" + tag + "@sha256:x"},
		Container{IdentityKey: key, TagChange: tc}
}

// Updates sharing IMMICH_VERSION go when both move to one tag.
func TestSharedTagGaps(t *testing.T) {
	u1, c1 := sharedUpdate("server", "v1.141.0")
	u2, c2 := sharedUpdate("ml", "v1.141.0")
	u3, c3 := sharedUpdate("db", "16")
	if drop := sharedTagGaps([]Update{u1, u2, u3}, []Container{c1, c2, c3}); len(drop) != 0 {
		t.Fatalf("together: %v", drop)
	}
	drop := sharedTagGaps([]Update{u1, u3}, []Container{c1, c3})
	if len(drop) != 1 || !strings.Contains(drop[0], "IMMICH_VERSION, which ml shares") {
		t.Fatalf("alone: %v", drop)
	}
	u2b, c2b := sharedUpdate("ml", "v1.140.9")
	if drop := sharedTagGaps([]Update{u1, u2b}, []Container{c1, c2b}); len(drop) != 2 {
		t.Fatalf("different tags: %v", drop)
	}
}
