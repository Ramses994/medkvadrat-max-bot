package reminders

import (
	"context"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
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
	seen := map[int64]bool{}
	for _, id := range msg.sent {
		seen[id] = true
	}
	if !seen[10] || !seen[20] {
		t.Fatalf("missing user in %v", msg.sent)
	}
}
