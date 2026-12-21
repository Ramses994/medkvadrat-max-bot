package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	MaxBotToken  string
	GatewayURL   string
	GatewayToken string
	DBPath       string

	ReminderEnabled           bool
	ReminderTick              time.Duration
	ReminderAllowlistPatients []int64
	BotLinkAllowlistPatients  []int64
	BotLinkAllowAll           bool
	KeyboardDebug             bool
	BookingNoticeEnabled      bool
	ConsentEnabled            bool
	ConsentAdsEnabled         bool
	ConsentServiceVersion     string
	ConsentAdsVersion         string
	ContactDebug              bool
	SeasonalNY                bool

	InternalListen   string
	BotInternalToken string

	PilotPolicyPoll time.Duration

	// NotifyExcludedServices / NotifyExcludedServiceIDs override built-in
	// «Проверка карты» / «Заявка в КЦ» when non-empty (CSV).
	NotifyExcludedServices   []string
	NotifyExcludedServiceIDs []string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		MaxBotToken:  os.Getenv("MAX_BOT_TOKEN"),
		GatewayURL:   os.Getenv("GATEWAY_URL"),
		GatewayToken: os.Getenv("GATEWAY_TOKEN"),
		DBPath:       os.Getenv("DB_PATH"),
	}

	if cfg.MaxBotToken == "" {
		return nil, fmt.Errorf("не задан MAX_BOT_TOKEN")
	}
	if cfg.GatewayURL == "" {
		return nil, fmt.Errorf("не задан GATEWAY_URL")
	}
	if cfg.GatewayToken == "" {
		return nil, fmt.Errorf("не задан GATEWAY_TOKEN")
	}
	if cfg.DBPath == "" {
		cfg.DBPath = "./data/bot.db"
	}

	cfg.ReminderEnabled = envBoolDefaultTrue("REMINDER_ENABLED", true)
	tick, err := envDuration("REMINDER_TICK", 5*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("REMINDER_TICK: %w", err)
	}
	cfg.ReminderTick = tick
	cfg.ReminderAllowlistPatients = parseCSVInt64s(os.Getenv("REMINDER_ALLOWLIST_PATIENTS"))
	linkRaw := strings.TrimSpace(os.Getenv("BOT_LINK_ALLOWLIST_PATIENTS"))
	if linkRaw == "*" {
		cfg.BotLinkAllowAll = true
	} else {
		cfg.BotLinkAllowlistPatients = parseCSVInt64s(linkRaw)
	}
	cfg.KeyboardDebug = envBoolDefaultFalse("KEYBOARD_DEBUG", false)
	cfg.BookingNoticeEnabled = envBoolDefaultFalse("BOOKING_NOTICE_ENABLED", false)
	cfg.ConsentEnabled = envBoolDefaultFalse("BOT_CONSENT_ENABLED", false)
	cfg.ConsentAdsEnabled = envBoolDefaultFalse("BOT_CONSENT_ADS_ENABLED", false)
	cfg.ConsentServiceVersion = envDefault("BOT_CONSENT_SERVICE_VERSION", "service-v1")
	cfg.ConsentAdsVersion = envDefault("BOT_CONSENT_ADS_VERSION", "ads-v1")
	cfg.ContactDebug = envBoolDefaultFalse("MAX_CONTACT_DEBUG", false)
	cfg.SeasonalNY = envBoolDefaultFalse("SEASONAL_NY", false)
	cfg.InternalListen = envDefault("INTERNAL_LISTEN", ":8081")
	cfg.BotInternalToken = strings.TrimSpace(os.Getenv("BOT_INTERNAL_TOKEN"))

	pollSec, err := envIntDefault("PILOT_POLICY_POLL_SEC", 60)
	if err != nil {
		return nil, fmt.Errorf("PILOT_POLICY_POLL_SEC: %w", err)
	}
	if pollSec <= 0 {
		pollSec = 60
	}
	cfg.PilotPolicyPoll = time.Duration(pollSec) * time.Second

	if raw := strings.TrimSpace(os.Getenv("NOTIFY_EXCLUDED_SERVICES")); raw != "" {
		if parsed := parseCSVStrings(raw); len(parsed) > 0 {
			cfg.NotifyExcludedServices = parsed
		}
		// ",,," / whitespace-only CSV → keep nil so built-in exclusions stay active.
	}
	if raw := strings.TrimSpace(os.Getenv("NOTIFY_EXCLUDED_SERVICE_IDS")); raw != "" {
		if parsed := parseCSVStrings(raw); len(parsed) > 0 {
			cfg.NotifyExcludedServiceIDs = parsed
		}
	}

	return cfg, nil
}

func parseCSVStrings(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envIntDefault(key string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return 0, err
	}
	return n, nil
}

func parseCSVInt64s(raw string) []int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var id int64
		if _, err := fmt.Sscanf(p, "%d", &id); err != nil || id <= 0 {
			continue
		}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func envDefault(key, def string) string {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	return v
}

func envBoolDefaultTrue(key string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	switch strings.ToLower(v) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func envBoolDefaultFalse(key string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envDuration(key string, def time.Duration) (time.Duration, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, err
	}
	return d, nil
}
