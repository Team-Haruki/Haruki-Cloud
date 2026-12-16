package config

import (
	"testing"
	"time"
)

func TestBackendHTTPServerTimeouts(t *testing.T) {
	read, write, idle := BackendConfig{}.HTTPServerTimeouts()
	if read != HTTPServerReadTimeout || write != HTTPServerWriteTimeout || idle != HTTPServerIdleTimeout {
		t.Fatalf("defaults = %v/%v/%v", read, write, idle)
	}
	read, write, idle = BackendConfig{ReadTimeout: 5 * time.Second, WriteTimeout: -1, IdleTimeout: time.Minute}.HTTPServerTimeouts()
	if read != 5*time.Second || write != 0 || idle != time.Minute {
		t.Fatalf("explicit = %v/%v/%v", read, write, idle)
	}
	// The write timeout starts after the handler returns, but it must still
	// leave room for the largest legitimate responses, and the idle timeout
	// must outlast the proxy's 2m upstream keep-alive.
	if HTTPServerIdleTimeout <= 2*time.Minute {
		t.Fatalf("idle timeout %v does not outlast the proxy keep-alive", HTTPServerIdleTimeout)
	}
}

func TestBackendHTTPServerTimeoutEnvOverrides(t *testing.T) {
	t.Setenv("HARUKI_BACKEND_READ_TIMEOUT", "15s")
	t.Setenv("HARUKI_BACKEND_WRITE_TIMEOUT", "-1s")
	t.Setenv("HARUKI_BACKEND_IDLE_TIMEOUT", "4m")
	var cfg Config
	if err := ApplyEnvOverrides(&cfg); err != nil {
		t.Fatalf("ApplyEnvOverrides: %v", err)
	}
	read, write, idle := cfg.Backend.HTTPServerTimeouts()
	if read != 15*time.Second || write != 0 || idle != 4*time.Minute {
		t.Fatalf("env timeouts = %v/%v/%v", read, write, idle)
	}
}
