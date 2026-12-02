package reminders

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/servicefilter"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func TestProcessOne_ExcludedServiceSkipped(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/r.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(42, 6789, "79991234567", "A", time.Now())
	one := 1
	row := gateway.DueReminder{
		PlanningID: 99, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
		Service: "Проверка карты", DateConsultation: "2026-06-24 10:30",
	}
	gw := &fakeDueGateway{rows: []gateway.DueReminder{row}}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 0 {
		t.Fatalf("excluded service must not notify, sent=%v", msg.sent)
	}
}

func TestProcessOne_ExcludedServiceIDSkipped(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/rid.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(42, 6789, "79991234567", "A", time.Now())
	one := 1
	f := servicefilter.New(nil, []string{"1042"})
	row := gateway.DueReminder{
		PlanningID: 77, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", ServiceID: 1042, DateConsultation: "2026-06-24 10:30",
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: &fakeDueGateway{rows: []gateway.DueReminder{row}}, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789}, ServiceFilter: &f,
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 0 {
		t.Fatalf("service_id exclusion must block, sent=%v", msg.sent)
	}
}

func TestProcessOne_DeliversToAllLinkedUsers(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/r2.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(10, 6789, "79991234567", "A", time.Now())
	_ = store.LinkVerified(20, 6789, "79991234567", "B", time.Now())
	one := 1
	row := gateway.DueReminder{
		PlanningID: 88, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	gw := &fakeDueGateway{rows: []gateway.DueReminder{row}}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 2 {
		t.Fatalf("want both users, sent=%v", msg.sent)
	}
}

func TestProcessOne_PartialDeliveryRetriesOnlyFailedUser(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/partial.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(10, 6789, "79991234567", "A", time.Now())
	_ = store.LinkVerified(20, 6789, "79991234567", "B", time.Now())
	one := 1
	row := gateway.DueReminder{
		PlanningID: 55, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	gw := &fakeDueGateway{rows: []gateway.DueReminder{row}}
	msg := &fakeMessenger{onSend: func(userID int64) error {
		if userID == 20 {
			return errors.New("transient")
		}
		return nil
	}}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 1 || msg.sent[0] != 10 {
		t.Fatalf("first tick sent=%v", msg.sent)
	}
	sentA, _ := store.WasReminderSent(55, "d3", 10)
	sentB, _ := store.WasReminderSent(55, "d3", 20)
	if !sentA || sentB {
		t.Fatalf("marks A=%v B=%v", sentA, sentB)
	}

	msg.sent = nil
	msg.onSend = nil
	r.Tick(context.Background())
	if len(msg.sent) != 1 || msg.sent[0] != 20 {
		t.Fatalf("retry must target only B, sent=%v", msg.sent)
	}
}

func TestProcessOne_Panic_NoRawLeakInLogs(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/panic.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(7, 55, "79990001122", "Hidden", time.Now())
	one := 1
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	leak := "LEAK-PHONE-+79995550123-OTP-SECRET"
	r := &Runner{
		Gateway: &fakeDueGateway{rows: []gateway.DueReminder{{
			PlanningID: 901, PatientID: 55, MessengerNotify: &one, BotConsentService: "active",
			Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
		}}},
		Storage: store, Messenger: &panicMessenger{msg: leak},
		LinkAllowlist: []int64{55}, Allowlist: []int64{55},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	out := buf.String()
	if !strings.Contains(out, "class=panic") || !strings.Contains(out, "planning_id=901") ||
		!strings.Contains(out, "patient_id=55") || !strings.Contains(out, "user_id=7") {
		t.Fatalf("expected safe panic class with ids, got %q", out)
	}
	for _, s := range []string{leak, "+79995550123", "OTP-SECRET"} {
		if strings.Contains(out, s) {
			t.Fatalf("panic payload leaked %q in %q", s, out)
		}
	}
}

type panicMessenger struct{ msg string }

func (p *panicMessenger) SendToUser(context.Context, int64, string, int64, string) error {
	panic(p.msg)
}
