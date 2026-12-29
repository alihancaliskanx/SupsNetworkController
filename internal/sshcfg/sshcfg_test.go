package sshcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyAndRemovePreservesExisting(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".ssh", "config")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := "Host myserver\n    HostName 10.0.0.5\n"
	if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ApplyWithCommand(p, "corkscrew 192.168.49.1 8000 %h %p"); err != nil {
		t.Fatal(err)
	}
	if !Present(p) {
		t.Fatal("expected marker to be present")
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "Host myserver") || !strings.Contains(string(b), "ssh.github.com") {
		t.Fatalf("unexpected config content:\n%s", string(b))
	}

	if err := Remove(p); err != nil {
		t.Fatal(err)
	}
	if Present(p) {
		t.Fatal("expected marker to be removed")
	}
	b, _ = os.ReadFile(p)
	if string(b) != orig {
		t.Fatalf("expected original config restored, got:\n%q", string(b))
	}
}
