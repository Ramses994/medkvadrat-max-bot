package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/config"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/consenttext"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/handlers"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/internalapi"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/linkallow"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/notices"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/policy"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/reminders"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/servicefilter"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Ошибка загрузки конфига: %v", err)
	}

	if err := consenttext.Check(cfg.ConsentEnabled, cfg.ConsentAdsEnabled, cfg.ConsentServiceVersion, cfg.ConsentAdsVersion); err != nil {
		log.Fatalf("Согласия: %v", err)
	}

	store, err := storage.New(cfg.DBPath)
	if err != nil {
		log.Fatalf("Ошибка инициализации БД: %v", err)
	}
	defer store.Close()
	log.Printf("SQLite инициализирована: %s", cfg.DBPath)

	linkAllow := linkallow.New(cfg.BotLinkAllowlistPatients)
	if cfg.BotLinkAllowAll {
		linkAllow = linkallow.Everyone()
		log.Printf("link allowlist: everyone")
	} else {
		log.Printf("link allowlist: %d patients", len(linkAllow.IDs()))
	}
	if linkAllow.Empty() {
		log.Printf("WARNING: BOT_LINK_ALLOWLIST_PATIENTS is empty — linking disabled for everyone")
	}
	// Only drop invalid pending rows; env-only purge would drop dashboard pilot links before policy sync.
	if n, err := store.PurgeInvalidLinks(); err != nil {
		log.Printf("purge invalid user_links: %v", err)
	} else if n > 0 {
		log.Printf("purge invalid user_links: removed %d", n)
	}

	mc := maxclient.New(cfg.MaxBotToken)
	gw := gateway.New(cfg.GatewayURL, cfg.GatewayToken)

	ctx, cancel := signal.NotifyContext(context.Background(),
		syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	policyMgr := policy.NewManager(gw, store, cfg.BotLinkAllowlistPatients, cfg.ReminderAllowlistPatients, cfg.BotLinkAllowAll)

	me, err := mc.GetMe(ctx)
	if err != nil {
		log.Fatalf("MAX API не отвечает (проверь MAX_BOT_TOKEN): %v", err)
	}
	log.Printf("Бот авторизован: %s (@%s), user_id=%d",
		me.Name, me.Username, me.UserID)

	h := handlers.New(mc, gw, store)
	h.LinkAllow = linkAllow
	h.LinkAllowGet = policyMgr.LinkAllowSet
	policyMgr.OnLinkAllow = func(s linkallow.Set) {
		// Keep env bootstrap field in sync for tests/tools that still read LinkAllow.
		h.LinkAllow = s
	}
	h.KeyboardDebug = cfg.KeyboardDebug
	h.ContactDebug = cfg.ContactDebug
	h.SeasonalNY = cfg.SeasonalNY
	h.BotToken = cfg.MaxBotToken
	h.Consent = gw
	h.ConsentEnabled = cfg.ConsentEnabled
	h.AdsEnabled = cfg.ConsentAdsEnabled
	h.ServiceVersion = cfg.ConsentServiceVersion
	h.AdsVersion = cfg.ConsentAdsVersion
	if cfg.KeyboardDebug {
		log.Println("KEYBOARD_DEBUG=true: /start и «тест-кнопки» шлют demo-клавиатуру")
	}

	if len(cfg.ReminderAllowlistPatients) == 0 {
		log.Printf("WARNING: REMINDER_ALLOWLIST_PATIENTS is empty — reminders and booking notices disabled for everyone")
	}
	// nil names → built-in «Проверка карты» / «Заявка в КЦ»; explicit CSV overrides names.
	svcFilter := servicefilter.New(cfg.NotifyExcludedServices, cfg.NotifyExcludedServiceIDs)
	svcFilterPtr := &svcFilter
	if cfg.ReminderEnabled {
		runner := &reminders.Runner{
			Gateway:       gw,
			Storage:       store,
			Messenger:     reminders.NewMaxMessenger(mc),
			Allowlist:     cfg.ReminderAllowlistPatients,
			LinkAllowlist: cfg.BotLinkAllowlistPatients,
			LinkAllowAll:  cfg.BotLinkAllowAll,
			Policy:        policyMgr,
			ServiceFilter: svcFilterPtr,
		}
		go reminders.Start(ctx, cfg.ReminderTick, runner)
		log.Printf("Планировщик напоминаний запущен (тик %s)", cfg.ReminderTick)
	} else {
		log.Println("Планировщик напоминаний отключён (REMINDER_ENABLED=false)")
	}

	if cfg.BookingNoticeEnabled {
		if len(cfg.ReminderAllowlistPatients) == 0 {
			log.Printf("WARNING: BOOKING_NOTICE_ENABLED but REMINDER_ALLOWLIST_PATIENTS is empty — notices disabled")
		}
		go notices.Start(ctx, &notices.Runner{
			Gateway:       gw,
			Storage:       store,
			Sender:        textSender{mc},
			LinkAllow:     cfg.BotLinkAllowlistPatients,
			LinkAllowAll:  cfg.BotLinkAllowAll,
			ReminderAllow: cfg.ReminderAllowlistPatients,
			Policy:        policyMgr,
			ServiceFilter: svcFilterPtr,
		})
		log.Println("Уведомления о новых записях включены (тик 60s)")
	}

	// Start policy poll only after handlers/runners are wired (OnLinkAllow / LinkAllowGet).
	go policy.Start(ctx, cfg.PilotPolicyPoll, policyMgr)
	log.Printf("pilot policy sync started (tick %s)", cfg.PilotPolicyPoll)

	if cfg.BotInternalToken == "" {
		log.Println("BOT_INTERNAL_TOKEN пуст — внутренний OTP HTTP отключён")
	} else {
		otpSrv := &internalapi.Server{
			Token:     cfg.BotInternalToken,
			Store:     linkStore{store},
			Messenger: mc,
		}
		go func() {
			log.Printf("Внутренний OTP HTTP на %s", cfg.InternalListen)
			if err := otpSrv.ListenAndServe(ctx, cfg.InternalListen); err != nil {
				log.Printf("internal OTP HTTP: %v", err)
			}
		}()
	}

	log.Println("Long polling запущен. Ctrl+C для остановки.")
	runLongPolling(ctx, mc, h)
	log.Println("Остановка завершена")
}

// linkStore adapts storage.Storage to internalapi.LinkStore.
type linkStore struct{ s *storage.Storage }

func (l linkStore) VerifiedLinksByPhone(phone string, allowed []int64) ([]internalapi.Link, error) {
	rows, err := l.s.VerifiedLinksByPhone(phone, allowed)
	if err != nil {
		return nil, err
	}
	out := make([]internalapi.Link, 0, len(rows))
	for _, u := range rows {
		out = append(out, internalapi.Link{UserID: u.UserID, PatientID: u.PatientID, Phone: u.Phone})
	}
	return out, nil
}

type textSender struct{ c *maxclient.Client }

func (s textSender) SendText(ctx context.Context, userID int64, text string) error {
	return s.c.SendToUser(ctx, userID, text)
}

// runLongPolling — основной цикл.
// Держит соединение с MAX до 90 секунд, получает батч обновлений,
// отдаёт их хендлерам и переходит к следующей итерации.
func runLongPolling(ctx context.Context, mc *maxclient.Client, h *handlers.Handler) {
	var marker int64 = 0

	for {
		if ctx.Err() != nil {
			return
		}

		resp, err := mc.GetUpdates(ctx, marker, 90)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("GetUpdates: %v", err)
			// Бэкофф, чтобы не забить логи и не DoS-ить MAX при недоступности
			time.Sleep(3 * time.Second)
			continue
		}

		for i := range resp.Updates {
			handleOne(ctx, h, &resp.Updates[i])
		}
		marker = resp.Marker
	}
}

// handleOne — один апдейт в recover-обёртке, чтобы паника в хендлере
// не валила весь long-polling цикл.
func handleOne(ctx context.Context, h *handlers.Handler, u *maxclient.Update) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic в хендлере (update_type=%s): %v", u.UpdateType, r)
		}
	}()

	var err error
	switch u.UpdateType {
	case "bot_started":
		err = h.OnBotStarted(ctx, u)
	case "message_created":
		err = h.OnMessageCreated(ctx, u)
	case "message_callback":
		err = h.OnMessageCallback(ctx, u)
	default:
		log.Printf("пропускаем update_type=%s", u.UpdateType)
		return
	}
	if err != nil {
		log.Printf("ошибка обработки %s: %v", u.UpdateType, err)
	}
}
