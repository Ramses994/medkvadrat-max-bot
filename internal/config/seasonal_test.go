package config

import "testing"

func TestLoad_SeasonalNY(t *testing.T) {
	t.Setenv("MAX_BOT_TOKEN", "t")
	t.Setenv("GATEWAY_URL", "http://127.0.0.1")
	t.Setenv("GATEWAY_TOKEN", "t")
	t.Setenv("DB_PATH", t.TempDir()+"/bot.db")

	t.Setenv("SEASONAL_NY", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.SeasonalNY {
		t.Fatal("SEASONAL_NY=true must enable the flag")
	}

	t.Setenv("SEASONAL_NY", "false")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SeasonalNY {
		t.Fatal("SEASONAL_NY=false must disable the flag")
	}
}
