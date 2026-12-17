package notices

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/policy"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/reminders"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/servicefilter"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func TestTick_ExcludedServiceIDNotEnqueuedWhenReady(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/nid.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	raw, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, raw)

	row := consentRow(15, 100)
	row.Service = "Терапия"
	row.ServiceID = 1042
	f := servicefilter.New(nil, []string{"1042"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	mgr := policy.NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("Ready")
	}

	gw := &fakeGW{pages: []gateway.NewBookingsPage{{Items: []gateway.NewBooking{row}}}}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send, Policy: mgr, ServiceFilter: &f,
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("service_id exclusion must block, n=%d", send.n)
	}
	if _, _, _, err := st.OutboxLookup(15, 1); err == nil {
		t.Fatal("must not enqueue excluded service_id")
	}
}

func TestTick_ExcludedServiceNotEnqueued(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	raw, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, raw)

	row := consentRow(5, 100)
	row.Service = "Заявка в КЦ"
	gw := &fakeGW{pages: []gateway.NewBookingsPage{{Items: []gateway.NewBooking{row}}}}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("excluded must not send, n=%d", send.n)
	}
	if _, _, _, err := st.OutboxLookup(5, 1); err == nil {
		t.Fatal("excluded must not enqueue")
	}
}

func TestTick_EnqueuesAllLinkedUsers(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n2.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	_ = st.LinkVerified(2, 100, "79990000000", "B", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	raw, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, raw)

	row := consentRow(9, 100)
	gw := &fakeGW{
		pages: []gateway.NewBookingsPage{{Items: []gateway.NewBooking{row}}},
		live:  map[int64]gateway.BookingSnapshot{9: {NewBooking: row}},
	}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 2 {
		t.Fatalf("want 2 sends for 2 users, n=%d", send.n)
	}
	for _, uid := range []int64{1, 2} {
		status, _, _, err := st.OutboxLookup(9, uid)
		if err != nil || status != "sent" {
			t.Fatalf("user %d status=%s err=%v", uid, status, err)
		}
	}
}

func TestTick_NotificationsDisabledRespectedWhenReady(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n3.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(11, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{11: {NewBooking: row}}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[100],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	mgr := policy.NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("Ready")
	}

	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send, Policy: mgr,
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("disabled card must not send, n=%d", send.n)
	}
	status, reason, _, err := st.OutboxLookup(11, 1)
	if err != nil || status != "dropped" || reason != "notifications_disabled" {
		t.Fatalf("status=%s reason=%s err=%v", status, reason, err)
	}
}

func TestTick_ReadyFalseSoftDefer(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n4.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(12, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{12: {NewBooking: row}}}
	mgr := policy.NewManager(gateway.New("http://127.0.0.1:1", "t"), st, []int64{100}, []int64{100}, false)
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send, Policy: mgr,
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatal("must soft-defer before Ready")
	}
	status, _, attempts, err := st.OutboxLookup(12, 1)
	if err != nil || status != "pending" || attempts != 0 {
		t.Fatalf("status=%s attempts=%d err=%v", status, attempts, err)
	}
}

func TestSendOutbox_SendFailure_NoRawLeak(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n5.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(13, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{13: {NewBooking: row}}}

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	r := &Runner{
		Gateway: gw, Storage: st,
		Sender:    &failSend{err: "LEAK-PHONE-+79995550123-OTP"},
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.flushOutbox(context.Background(), now)
	out := buf.String()
	if !strings.Contains(out, "class=send_failed") {
		t.Fatalf("expected class log, got %q", out)
	}
	if strings.Contains(out, "LEAK-PHONE") || strings.Contains(out, "+79995550123") {
		t.Fatalf("raw send error leaked: %q", out)
	}
}

type failSend struct{ err string }

func (f *failSend) SendText(context.Context, int64, string) error {
	return &sendErr{f.err}
}

type sendErr struct{ s string }

func (e *sendErr) Error() string { return e.s }
