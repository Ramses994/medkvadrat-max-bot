package reminders

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func TestProcessOne_DateParseFailure_NoRawValueOrErrorInLogs(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(7, 55, "79990001122", "Hidden", time.Now())

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	secretDate := "LEAK-DATE-1999-99-99 SECRET-CODE"
	r := &Runner{
		Gateway:       &fakeDueGateway{},
		Storage:       store,
		Messenger:     &fakeMessenger{},
		LinkAllowlist: []int64{55},
		Allowlist:     []int64{55},
	}
	notify := 1
	r.processOne(context.Background(), &gateway.DueReminder{
		PlanningID:        901,
		PatientID:         55,
		PatientName:       "Секрет Секретович",
		DateConsultation:  secretDate,
		MessengerNotify:   &notify,
		BotConsentService: "1",
	}, msk(2026, time.June, 21, 10, 30), MoscowLocation())

	out := buf.String()
	if !strings.Contains(out, "class=date_consultation_parse_failed") || !strings.Contains(out, "planning_id=901") {
		t.Fatalf("expected safe class log, got %q", out)
	}
	for _, leak := range []string{secretDate, "Секрет", "SECRET-CODE", "LEAK-DATE", "cannot parse", "parsing time"} {
		if strings.Contains(out, leak) {
			t.Fatalf("sensitive value leaked %q in %q", leak, out)
		}
	}
}
