package discord

import (
	"strings"
	"testing"

	"github.com/DragonDrew/ddum/internal/bot/store"
	"github.com/DragonDrew/ddum/internal/protocol"
)

// An agent's update is approvable when its agent can update itself and
// nothing but its being an agent holds it.
func TestAgentUpdateMessage(t *testing.T) {
	l := updateLine{C: store.Container{Self: protocol.SelfAgent, Protected: true, DdumLabels: map[string]string{}},
		Reason: "protected: update this component manually, then re-run /update check"}
	old := store.Host{Capabilities: []string{protocol.CapActionDeploy}}
	capable := store.Host{Capabilities: []string{protocol.CapActionDeploy, protocol.CapActionAgentUpdate}}
	if r := selfUpdateReason(l, old); !strings.Contains(r, "can't update itself yet") {
		t.Errorf("older agent: %q", r)
	}
	if r := selfUpdateReason(l, capable); r != "" {
		t.Errorf("capable agent: %q", r)
	}
	l.C.DdumLabels["ddum.protected"] = "true"
	if r := selfUpdateReason(l, capable); !strings.Contains(r, "ddum.protected") {
		t.Errorf("labelled: %q", r)
	}
	l.C.DdumLabels = map[string]string{}
	m := selfUpdateMessage(l, capable, "offer")
	if s := text(Response{Message: m}); !strings.Contains(s, "ddum agent update available") || buttons(m)[customID(actSelfUpdate, "offer")] {
		t.Errorf("message:\n%s\nbuttons %v", s, buttons(m))
	}
}
