package config

import (
	"os"
	"testing"
)

func TestLoad_NotifyExcludedServicesSeparatorsOnlyKeepsDefaults(t *testing.T) {
	t.Setenv("MAX_BOT_TOKEN", "t")
	t.Setenv("GATEWAY_URL", "http://127.0.0.1")
	t.Setenv("GATEWAY_TOKEN", "t")
	t.Setenv("DB_PATH", t.TempDir()+"/bot.db")
	t.Setenv("NOTIFY_EXCLUDED_SERVICES", ",,,")
	_ = os.Unsetenv("NOTIFY_EXCLUDED_SERVICE_IDS")

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NotifyExcludedServices != nil {
		t.Fatalf("separators-only must leave names nil for built-ins, got %#v", cfg.NotifyExcludedServices)
	}
}
