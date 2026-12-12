package config

import (
	"strings"
	"testing"
)

// clearEnv makes a test independent of the settings in the caller's shell.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ADDR", "DATABASE_URL", "TD_API_KEY", "CREDITS_PER_MINUTE", "STREAM_ENABLED"} {
		t.Setenv(name, "")
	}
}

func TestFlagBeatsEnvBeatsDefault(t *testing.T) {
	clearEnv(t)
	t.Setenv("ADDR", ":7001")
	t.Setenv("DATABASE_URL", "postgres://env@db/engine")
	t.Setenv("STREAM_ENABLED", "false")

	var c Config
	fs := c.Flags()
	if err := fs.Parse([]string{"--addr", ":7002"}); err != nil {
		t.Fatal(err)
	}
	if err := FromEnv(fs); err != nil {
		t.Fatal(err)
	}

	if c.Addr != ":7002" {
		t.Errorf("Addr = %q, want the flag's :7002", c.Addr)
	}
	if c.DatabaseURL != "postgres://env@db/engine" {
		t.Errorf("DatabaseURL = %q, want the environment's value", c.DatabaseURL)
	}
	if c.StreamEnabled {
		t.Error("StreamEnabled = true, want the environment's false")
	}
	if c.CreditsPerMinute != 610 {
		t.Errorf("CreditsPerMinute = %d, want the default 610", c.CreditsPerMinute)
	}
}

func TestFromEnvNamesTheBadVariable(t *testing.T) {
	clearEnv(t)
	t.Setenv("CREDITS_PER_MINUTE", "many")

	var c Config
	err := FromEnv(c.Flags())
	if err == nil || !strings.Contains(err.Error(), "CREDITS_PER_MINUTE") {
		t.Fatalf("err = %v, want one that names CREDITS_PER_MINUTE", err)
	}
}

func TestValidate(t *testing.T) {
	clearEnv(t)

	var c Config
	if err := FromEnv(c.Flags()); err != nil {
		t.Fatal(err)
	}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "TD_API_KEY") || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("err = %v, want one that names TD_API_KEY and DATABASE_URL", err)
	}

	c.TDAPIKey = "key"
	c.DatabaseURL = "postgres://engine:hunter2@db:5432/engine"
	if err := c.Validate(); err != nil {
		t.Fatalf("defaults plus a key and a database URL: %v", err)
	}

	// The second one has an "@" in the password that is not percent-encoded.
	for _, bad := range []string{"host=db password=hunter2", "postgres://engine:p@hunter2@db:5432/engine"} {
		c.DatabaseURL = bad
		err = c.Validate()
		if err == nil {
			t.Fatalf("the database setting %q was accepted", bad)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error repeats the password: %v", err)
		}
	}
	c.DatabaseURL = "postgres://engine:p%40hunter2@db:5432/engine"
	if err := c.Validate(); err != nil {
		t.Fatalf("a password with a percent-encoded @: %v", err)
	}

	c.DatabaseURL = "postgres://engine:hunter2@db:5432/engine"
	c.CreditsPerMinute = 0
	if err := c.Validate(); err == nil {
		t.Fatal("zero credits per minute was accepted")
	}
}
