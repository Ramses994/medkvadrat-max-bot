package notices

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/policy"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/reminders"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

type fakeGW struct {
	calls           int
	ids             []int64
	pages           []gateway.NewBookingsPage
	live            map[int64]gateway.BookingSnapshot
	bookingErr      error
	statusFor       func(planningID int64) int
	byPhone         map[string][]gateway.Patient
	searchErr       error
	searchCalls     int
	searchFailAfter int
	failPhoneOnce   string
}

func (f *fakeGW) NewBookings(_ context.Context, patientIDs []int64, cursor *gateway.BookingCursor, limit int) (gateway.NewBookingsPage, error) {
	f.calls++
	f.ids = patientIDs
	if len(f.pages) == 0 {
		return gateway.NewBookingsPage{}, nil
	}
	p := f.pages[0]
	if len(f.pages) > 1 {
		f.pages = f.pages[1:]
	}
	if f.live == nil {
		f.live = map[int64]gateway.BookingSnapshot{}
	}
	for _, it := range p.Items {
		f.live[it.PlanningID] = gateway.BookingSnapshot{NewBooking: it}
	}
	return p, nil
}

func (f *fakeGW) BookingByPlanningID(_ context.Context, planningID int64) (gateway.BookingSnapshot, error) {
	if f.bookingErr != nil {
		return gateway.BookingSnapshot{}, f.bookingErr
	}
	if f.statusFor != nil {
		if st := f.statusFor(planningID); st >= 500 {
			return gateway.BookingSnapshot{}, &gateway.Error{Op: "booking", Status: st}
		}
	}
	if f.live != nil {
		if s, ok := f.live[planningID]; ok {
			return s, nil
		}
	}
	return gateway.BookingSnapshot{}, &gateway.Error{Op: "booking", Status: 404, Code: "NOT_FOUND"}
}

func (f *fakeGW) SearchByPhone(_ context.Context, phone string) ([]gateway.Patient, error) {
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	if f.failPhoneOnce != "" && phone == f.failPhoneOnce {
		f.failPhoneOnce = ""
		return nil, errors.New("search down")
	}
	f.searchCalls++
	if f.searchFailAfter > 0 && f.searchCalls > f.searchFailAfter {
		return nil, errors.New("search down")
	}
	if f.byPhone != nil {
		return f.byPhone[phone], nil
	}
	seen := map[int64]struct{}{}
	var out []gateway.Patient
	add := func(id int64) {
		if id <= 0 {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, gateway.Patient{PatientID: int(id), BirthDate: "1990-01-01"})
	}
	for _, p := range f.pages {
		for _, it := range p.Items {
			add(it.PatientID)
		}
	}
	for _, s := range f.live {
		add(s.PatientID)
	}
	return out, nil
}

type fakeSend struct {
	n     int
	tries int
	err   error
}

func (f *fakeSend) SendText(context.Context, int64, string) error {
	f.tries++
	if f.err != nil {
		return f.err
	}
	f.n++
	return nil
}

func consentRow(planningID, patientID int64) gateway.NewBooking {
	one := 1
	return gateway.NewBooking{
		DueReminder: gateway.DueReminder{
			PlanningID: planningID, PatientID: patientID, DoctorName: "Иванов", Service: "Прием",
			MessengerNotify: &one, ApptVersion: "ver-a", BranchID: 3, BranchCode: "Куркино",
			DateConsultation: "2026-06-26 19:30",
		},
		CreatedAt: "2026-06-23 11:30:00.123",
	}
}

func TestFirstTickDoesNotSendHistory(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	gw := &fakeGW{pages: []gateway.NewBookingsPage{{Items: []gateway.NewBooking{consentRow(1, 100)}}}}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: &fakeSend{},
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation()) },
	}
	r.Tick(context.Background())
	if gw.calls != 0 {
		t.Fatalf("first tick must not query history, calls=%d", gw.calls)
	}
}

func TestRetryThenSuccessAndEmptyAllowlist(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	_ = st.Link(2, 0, "79991111111", "pending")
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	cur, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, cur)
	row := consentRow(9, 100)
	gw := &fakeGW{pages: []gateway.NewBookingsPage{{
		Items:      []gateway.NewBooking{row},
		NextCursor: &gateway.BookingCursor{CreatedAt: row.CreatedAt, PlanningID: row.PlanningID},
	}}}
	send := &fakeSend{err: errors.New("max down")}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatal("first send must fail")
	}
	send.err = nil
	r.Now = func() time.Time { return now.Add(2 * time.Minute) }
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("retry sent=%d", send.n)
	}
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("duplicate sent=%d", send.n)
	}
	if len(gw.ids) != 1 || gw.ids[0] != 100 {
		t.Fatalf("ids=%v", gw.ids)
	}

	gw.calls = 0
	r.ReminderAllow = nil
	r.Tick(context.Background())
	if gw.calls != 0 {
		t.Fatal("empty reminder allowlist must not query")
	}
}

func TestAudienceOver500Skipped(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	allow := make([]int64, 501)
	for i := range allow {
		id := int64(i + 1)
		allow[i] = id
		_ = st.LinkVerified(id, id, "79990000000", "A", time.Now())
	}
	pats := make([]gateway.Patient, len(allow))
	for i, id := range allow {
		pats[i] = gateway.Patient{PatientID: int(id), BirthDate: "1990-01-01"}
	}
	gw := &fakeGW{byPhone: map[string][]gateway.Patient{"79990000000": pats}}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: &fakeSend{},
		LinkAllow: allow, ReminderAllow: allow,
		Now: func() time.Time { return time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation()) },
	}
	cur, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, cur)
	r.Tick(context.Background())
	if gw.calls != 0 {
		t.Fatalf("501 patients must skip, calls=%d", gw.calls)
	}
}

func TestPaginationTwoHundredOne(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	cur, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, cur)
	page1 := make([]gateway.NewBooking, 200)
	for i := range page1 {
		page1[i] = consentRow(int64(i+1), 100)
	}
	gw := &fakeGW{pages: []gateway.NewBookingsPage{
		{Items: page1, HasMore: true, NextCursor: &gateway.BookingCursor{CreatedAt: "2026-06-23 11:00:00.001", PlanningID: 200}},
		{Items: []gateway.NewBooking{consentRow(201, 100)}, HasMore: false, NextCursor: &gateway.BookingCursor{CreatedAt: "2026-06-23 11:00:00.002", PlanningID: 201}},
	}}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: &fakeSend{},
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if gw.calls != 2 {
		t.Fatalf("calls=%d", gw.calls)
	}
}

func TestWaitlistNoticeDropped(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	cur, _ := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	_ = st.SetKV(storage.BookingNoticeCursorKey, cur)
	row := consentRow(11, 100)
	row.IsWaitlist = true
	row.Service = "Прием терапевта"
	gw := &fakeGW{pages: []gateway.NewBookingsPage{{
		Items:      []gateway.NewBooking{row},
		NextCursor: &gateway.BookingCursor{CreatedAt: row.CreatedAt, PlanningID: row.PlanningID},
	}}}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("waitlist notice must not send, n=%d", send.n)
	}
}

func seedPending(t *testing.T, st *storage.Storage, row gateway.NewBooking, now time.Time) {
	t.Helper()
	one := 1
	if row.MessengerNotify == nil {
		row.MessengerNotify = &one
	}
	err := st.EnqueueNoticesAndCursor([]storage.OutboxItem{{
		PlanningID: row.PlanningID, PatientID: row.PatientID, UserID: 1,
		BranchID: row.BranchID, BranchCode: row.BranchCode, DoctorName: row.DoctorName,
		Service: row.Service, DateConsultation: row.DateConsultation,
		MessengerNotify: row.MessengerNotify, IsWaitlist: row.IsWaitlist, ApptVersion: row.ApptVersion,
	}}, `{"created_at":"2026-06-23 10:00:00.000","planning_id":0}`, now)
	if err != nil {
		t.Fatal(err)
	}
}

func TestOutboxRecheckDrops(t *testing.T) {
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	cases := []struct {
		name   string
		mutate func(*storage.Storage, *fakeGW, gateway.NewBooking)
		reason string
	}{
		{"unlinked", func(st *storage.Storage, gw *fakeGW, row gateway.NewBooking) {
			_ = st.Unlink(1)
			gw.live = map[int64]gateway.BookingSnapshot{row.PlanningID: {NewBooking: row}}
		}, "unlinked"},
		{"not_allowed", func(st *storage.Storage, gw *fakeGW, row gateway.NewBooking) {
			gw.live = map[int64]gateway.BookingSnapshot{row.PlanningID: {NewBooking: row}}
		}, "not_allowed"},
		{"consent", func(st *storage.Storage, gw *fakeGW, row gateway.NewBooking) {
			zero := 0
			row.MessengerNotify = &zero
			gw.live = map[int64]gateway.BookingSnapshot{row.PlanningID: {NewBooking: row}}
		}, "consent"},
		{"cancelled", func(st *storage.Storage, gw *fakeGW, row gateway.NewBooking) {
			snap := gateway.BookingSnapshot{NewBooking: row, Cancelled: true}
			gw.live = map[int64]gateway.BookingSnapshot{row.PlanningID: snap}
		}, "cancelled"},
		{"changed", func(st *storage.Storage, gw *fakeGW, row gateway.NewBooking) {
			row.ApptVersion = "ver-b"
			gw.live = map[int64]gateway.BookingSnapshot{row.PlanningID: {NewBooking: row}}
		}, "changed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := storage.New(t.TempDir() + "/b.db")
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
			row := consentRow(40, 100)
			seedPending(t, st, row, now)
			gw := &fakeGW{}
			tc.mutate(st, gw, row)
			send := &fakeSend{}
			r := &Runner{
				Gateway: gw, Storage: st, Sender: send,
				LinkAllow: []int64{100}, ReminderAllow: []int64{100},
				Now: func() time.Time { return now },
			}
			if tc.name == "not_allowed" {
				r.ReminderAllow = []int64{999}
			}
			r.Tick(context.Background())
			if send.n != 0 {
				t.Fatalf("sent=%d", send.n)
			}
			status, reason, _, err := st.OutboxLookup(40, 1)
			if err != nil || status != "dropped" || reason != tc.reason {
				t.Fatalf("status=%s reason=%s err=%v", status, reason, err)
			}
		})
	}
}

func TestOutboxRecheck_WaitsUntilPolicyReady(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(70, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{70: {NewBooking: row}}}
	send := &fakeSend{}
	mgr := policy.NewManager(gateway.New("http://127.0.0.1:1", "t"), st, []int64{100}, []int64{100}, false)
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100}, Policy: mgr,
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("must not send before first policy snapshot, sent=%d", send.n)
	}
	status, _, attempts, err := st.OutboxLookup(70, 1)
	if err != nil || status != "pending" || attempts != 0 {
		t.Fatalf("expected soft pending status=%s attempts=%d err=%v", status, attempts, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[100],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	mgr2 := policy.NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr2.SyncOnce(context.Background())
	r.Policy = mgr2
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("disabled after snapshot must not send, sent=%d", send.n)
	}
	status, reason, _, err := st.OutboxLookup(70, 1)
	if err != nil || status != "dropped" || reason != "notifications_disabled" {
		t.Fatalf("status=%s reason=%s err=%v", status, reason, err)
	}
}

func TestOutboxRecheck_PolicyDashboardOnlyAllowed(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(60, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{60: {NewBooking: row}}}
	send := &fakeSend{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	mgr := policy.NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false) // env empty — only dashboard policy
	mgr.SyncOnce(context.Background())

	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: nil, ReminderAllow: nil, Policy: mgr,
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("dashboard-only participant must pass outboxRecheck, sent=%d", send.n)
	}
}

func TestOutboxRecheck_NotificationsDisabledBlocksPending(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(61, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{61: {NewBooking: row}}}
	send := &fakeSend{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[100],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	mgr := policy.NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())

	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100}, Policy: mgr,
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatalf("disabled patient must not receive pending notice, sent=%d", send.n)
	}
	status, reason, _, err := st.OutboxLookup(61, 1)
	if err != nil || status != "dropped" || reason != "notifications_disabled" {
		t.Fatalf("status=%s reason=%s err=%v", status, reason, err)
	}
}

func TestOutboxTooLateDropped(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 26, 18, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(50, 100)
	row.DateConsultation = "2026-06-26 19:30"
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{50: {NewBooking: row}}}
	send := &fakeSend{}
	r := &Runner{Gateway: gw, Storage: st, Sender: send, LinkAllow: []int64{100}, ReminderAllow: []int64{100}, Now: func() time.Time { return now }}
	r.Tick(context.Background())
	if send.n != 0 {
		t.Fatal("must drop too_late")
	}
	status, reason, _, _ := st.OutboxLookup(50, 1)
	if status != "dropped" || reason != "too_late" {
		t.Fatalf("%s %s", status, reason)
	}
}

func TestOutboxEightFailuresDropped(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.LinkVerified(1, 100, "79990000000", "A", time.Now())
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(60, 100)
	seedPending(t, st, row, now)
	gw := &fakeGW{live: map[int64]gateway.BookingSnapshot{60: {NewBooking: row}}}
	send := &fakeSend{err: errors.New("max down")}
	r := &Runner{Gateway: gw, Storage: st, Sender: send, LinkAllow: []int64{100}, ReminderAllow: []int64{100}, Now: func() time.Time { return now }}
	for i := 0; i < 8; i++ {
		r.Now = func() time.Time { return now.Add(time.Duration(i) * time.Hour) }
		r.Tick(context.Background())
	}
	status, reason, attempts, err := st.OutboxLookup(60, 1)
	if err != nil || status != "dropped" || attempts != 8 || reason != "attempts" {
		t.Fatalf("status=%s attempts=%d reason=%s err=%v", status, attempts, reason, err)
	}
	if send.tries != 8 {
		t.Fatalf("http tries=%d want 8 (no ninth)", send.tries)
	}
	if send.n != 0 {
		t.Fatal("no successful sends")
	}
}

func TestEnqueue_SearchErrorKeepsCursorThenDeliversOnce(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	if err := st.LinkVerified(7, 100, "79990000000", "A", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	cur, err := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	if err != nil {
		t.Fatalf("check=3 cursor_class=%t", err != nil)
	}
	if err := st.SetKV(storage.BookingNoticeCursorKey, cur); err != nil {
		t.Fatalf("check=4 kv_class=%t", err != nil)
	}
	row := consentRow(91, 100)
	row.PatientPhone = "79990000000"
	gw := &fakeGW{
		pages: []gateway.NewBookingsPage{{
			Items:      []gateway.NewBooking{row},
			NextCursor: &gateway.BookingCursor{CreatedAt: row.CreatedAt, PlanningID: row.PlanningID},
		}},
		byPhone: map[string][]gateway.Patient{
			"79990000000": {{PatientID: 100, BirthDate: "1990-01-01"}},
		},
		searchFailAfter: 1,
	}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	got, err := st.GetKV(storage.BookingNoticeCursorKey)
	if err != nil || got != cur {
		t.Fatalf("check=5 cursor_held moved=%t err_class=%t", got != cur, err != nil)
	}
	if _, _, _, lookErr := st.OutboxLookup(91, 7); lookErr == nil {
		t.Fatal("check=6 enqueued_during_search_error")
	}
	if send.n != 0 {
		t.Fatalf("check=7 sent_during_search_error n=%d", send.n)
	}
	gw.searchFailAfter = 0
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("check=8 delivered_once n=%d", send.n)
	}
	status, _, _, err := st.OutboxLookup(91, 7)
	if err != nil || status != "sent" {
		t.Fatalf("check=9 status=%s err_class=%t", status, err != nil)
	}
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("check=10 duplicate n=%d", send.n)
	}
}

func TestEnqueue_AgeLookupSearchErrorKeepsCursorThenDeliversOnce(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	const linkPhone = "79990000000"
	const apptPhone = "79990000011"
	if err := st.LinkVerified(7, 100, linkPhone, "A", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	cur, err := storage.EncodeCursor("2026-06-23 10:00:00.000", 0)
	if err != nil {
		t.Fatalf("check=3 cursor_class=%t", err != nil)
	}
	if err := st.SetKV(storage.BookingNoticeCursorKey, cur); err != nil {
		t.Fatalf("check=4 kv_class=%t", err != nil)
	}
	row := consentRow(92, 100)
	row.PatientPhone = apptPhone
	card := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01"}
	gw := &fakeGW{
		pages: []gateway.NewBookingsPage{{
			Items:      []gateway.NewBooking{row},
			NextCursor: &gateway.BookingCursor{CreatedAt: row.CreatedAt, PlanningID: row.PlanningID},
		}},
		byPhone: map[string][]gateway.Patient{
			linkPhone: {card},
			apptPhone: {card},
		},
		// Age lookup searches the appointment phone. Expand and direct membership use the link phone.
		// One failure there must not enqueue; a later success of that phone still delivers once.
		failPhoneOnce: apptPhone,
	}
	send := &fakeSend{}
	r := &Runner{
		Gateway: gw, Storage: st, Sender: send,
		LinkAllow: []int64{100}, ReminderAllow: []int64{100},
		Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	got, err := st.GetKV(storage.BookingNoticeCursorKey)
	if err != nil || got != cur {
		t.Fatalf("check=5 cursor_held moved=%t err_class=%t", got != cur, err != nil)
	}
	if _, _, _, lookErr := st.OutboxLookup(92, 7); lookErr == nil {
		t.Fatal("check=6 enqueued_during_age_lookup_error")
	}
	if send.n != 0 {
		t.Fatalf("check=7 sent_during_age_lookup_error n=%d", send.n)
	}
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("check=8 delivered_once n=%d", send.n)
	}
	status, _, _, err := st.OutboxLookup(92, 7)
	if err != nil || status != "sent" {
		t.Fatalf("check=9 status=%s err_class=%t", status, err != nil)
	}
	r.Tick(context.Background())
	if send.n != 1 {
		t.Fatalf("check=10 duplicate n=%d", send.n)
	}
}
