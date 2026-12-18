package notices

import (
	"context"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/reminders"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func TestAlternatePhoneField_NoticeUsesVerifiedAppointmentPhone(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/alt.db")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	if err := st.LinkVerified(7, 100, "79990000011", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	if err := st.LinkVerified(8, 200, "79990000022", "Other", now); err != nil {
		t.Fatalf("check=3 link_class=%t", err != nil)
	}
	cur, err := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	if err != nil {
		t.Fatalf("check=4 cursor_class=%t", err != nil)
	}
	if err := st.SetKV(storage.BookingNoticeCursorKey, cur); err != nil {
		t.Fatalf("check=5 kv_class=%t", err != nil)
	}
	one := 1
	row := gateway.NewBooking{
		DueReminder: gateway.DueReminder{
			PlanningID: 81, PatientID: 101, PatientPhone: "79990000022",
			MessengerNotify: &one, BotConsentService: "active",
			Service: "Терапия", DateConsultation: "2026-06-26 19:30", ApptVersion: "v1",
			BranchID: 3,
		},
		CreatedAt: "2026-06-23 11:30:00.123",
	}
	gw := &fakeGW{
		pages: []gateway.NewBookingsPage{{
			Items:      []gateway.NewBooking{row},
			NextCursor: &gateway.BookingCursor{CreatedAt: row.CreatedAt, PlanningID: row.PlanningID},
		}},
		byPhone: map[string][]gateway.Patient{
			"79990000011": {{PatientID: 100, BirthDate: "1990-01-01"}},
			"79990000022": {
				{PatientID: 200, BirthDate: "1988-01-01"},
				{PatientID: 101, BirthDate: "2015-01-01"},
			},
		},
	}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100, 200}, ReminderAllow: []int64{100, 200},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("check=6 alt_notice sent_n=%d", send.n)
	}
	status, _, _, err := st.OutboxLookup(81, 8)
	if err != nil || status != "sent" {
		t.Fatalf("check=7 alt_user status=%s err_class=%t", status, err != nil)
	}
	_, _, _, err = st.OutboxLookup(81, 7)
	if err == nil {
		t.Fatalf("check=8 other_link_phone enqueued=true")
	}
}
