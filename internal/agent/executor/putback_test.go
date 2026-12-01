package executor

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DragonDrew/ddum/internal/protocol"
)

func TestPutBackEditsRestoresTheFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, ".env")
	os.WriteFile(a, []byte("image: app:2\n"), 0o644) // already edited
	os.WriteFile(b, []byte("TAG=2\n"), 0o644)
	x := &Executor{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	se := x.putBackEdits(fail(protocol.FailDeploy, "edit the tag of db: boom"),
		map[string][]byte{a: []byte("image: app:1\n"), b: []byte("TAG=1\n")}, true)
	if got, _ := os.ReadFile(a); string(got) != "image: app:1\n" {
		t.Errorf("compose.yaml = %q", got)
	}
	if got, _ := os.ReadFile(b); string(got) != "TAG=1\n" {
		t.Errorf(".env = %q", got)
	}
	if !strings.Contains(se.msg, "were put back") {
		t.Errorf("message = %q", se.msg)
	}
	// A deploy had moved tags first: still a change.
	if se.code != protocol.FailDeploy {
		t.Errorf("code = %s", se.code)
	}
}

// A file that can't be put back doesn't stop the others, and each is named.
func TestPutBackEditsTriesEveryFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "compose.yaml")
	os.WriteFile(good, []byte("image: app:2\n"), 0o644)
	missing := filepath.Join(dir, "gone", ".env") // its folder doesn't exist: can't be written
	x := &Executor{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	se := x.putBackEdits(fail(protocol.FailDeploy, "edit: boom"),
		map[string][]byte{good: []byte("image: app:1\n"), missing: []byte("TAG=1\n")}, false)
	if got, _ := os.ReadFile(good); string(got) != "image: app:1\n" {
		t.Errorf("the good file wasn't put back: %q", got)
	}
	if !strings.Contains(se.msg, missing) || se.code != protocol.FailDeploy {
		t.Errorf("message %q, code %s", se.msg, se.code)
	}
}

// A rollback edits before any tag moves: every file back means nothing changed.
func TestPutBackEditsBeforeTagsChangedNothing(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "compose.yaml")
	os.WriteFile(a, []byte("image: app:2\n"), 0o644)
	x := &Executor{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	se := x.putBackEdits(fail(protocol.FailDeploy, "put back the tag: boom"), map[string][]byte{a: []byte("image: app:1\n")}, false)
	// FailIneligible is one the bot's ChangedNothing covers.
	if se.code != protocol.FailIneligible {
		t.Errorf("code %s should count as nothing changed", se.code)
	}
}
