package config

import (
	"path/filepath"
	"testing"
)

func TestStoreGetSet(t *testing.T) {
	p := filepath.Join(t.TempDir(), "SupsNetworkController", "config")
	s := &Store{Path: p}

	if got := s.Get(KeyProxyAddr); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
	if err := s.Set(KeyProxyAddr, "192.168.49.1:8000"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(KeySystem, "proxy"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(KeyProxyAddr, "10.0.0.2:1080"); err != nil {
		t.Fatal(err)
	}

	if got := s.Get(KeyProxyAddr); got != "10.0.0.2:1080" {
		t.Fatalf("expected updated addr, got %q", got)
	}
	if got := s.Get(KeySystem); got != "proxy" {
		t.Fatalf("expected proxy, got %q", got)
	}
}

func TestValidAddr(t *testing.T) {
	valid := []string{
		"192.168.49.1:8000",
		"127.0.0.1:1080",
		"proxy.local:8080",
		"a:1",
		"host-1.example.com:65535",
	}
	for _, a := range valid {
		if !ValidAddr(a) {
			t.Errorf("expected valid: %s", a)
		}
	}

	invalid := []string{
		"",
		"192.168.49.1",
		"192.168.49.1:0",
		"192.168.49.1:65536",
		"999.1.1.1:8000",
		":8000",
		"-bad.host:8000",
		"[::1]:8000",
	}
	for _, a := range invalid {
		if ValidAddr(a) {
			t.Errorf("expected invalid: %s", a)
		}
	}
}
