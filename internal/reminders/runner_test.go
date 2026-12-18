package reminders

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/policy"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

type fakeDueGateway struct {
	err            error
	bookingErr     error
	rows           []gateway.DueReminder
	calls          int
	bookingCalls   int
	lastPatients   []int64
	onBooking      func(id int64, row gateway.DueReminder) gateway.DueReminder
	byPhone        map[string][]gateway.Patient
	onSearch       func(phone string)
	membershipGone bool
	searchErr      error
	failPhoneOnce  string
}

func (f *fakeDueGateway) DueReminders(ctx context.Context, from, to time.Time, patientIDs []int64) ([]gateway.DueReminder, error) {
	f.calls++
	f.lastPatients = patientIDs
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *fakeDueGateway) BookingByPlanningID(_ context.Context, planningID int64) (gateway.BookingSnapshot, error) {
	f.bookingCalls++
	if f.bookingErr != nil {
		return gateway.BookingSnapshot{}, f.bookingErr
	}
	for _, row := range f.rows {
		if row.PlanningID == planningID {
			if f.onBooking != nil {
				row = f.onBooking(planningID, row)
			}
			return gateway.BookingSnapshot{NewBooking: gateway.NewBooking{DueReminder: row}}, nil
		}
	}
	return gateway.BookingSnapshot{}, errors.New("booking missing")
}

func (f *fakeDueGateway) SearchByPhone(_ context.Context, phone string) ([]gateway.Patient, error) {
	if f.onSearch != nil {
		f.onSearch(phone)
	}
	if f.failPhoneOnce != "" && phone == f.failPhoneOnce {
		f.failPhoneOnce = ""
		return nil, errors.New("search down")
	}
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	if f.membershipGone {
		return []gateway.Patient{}, nil
	}
	if f.byPhone != nil {
		return f.byPhone[phone], nil
	}
	seen := map[int64]struct{}{}
	var out []gateway.Patient
	for _, row := range f.rows {
		if row.PatientID <= 0 {
			continue
		}
		if _, ok := seen[row.PatientID]; ok {
			continue
		}
		seen[row.PatientID] = struct{}{}
		out = append(out, gateway.Patient{PatientID: int(row.PatientID), BirthDate: "1990-01-01"})
	}
	return out, nil
}

type fakeMessenger struct {
	sent   []int64
	err    error
	onSend func(userID int64) error
}

func (f *fakeMessenger) SendToUser(ctx context.Context, userID int64, text string, planningID int64, apptVersion string) error {
	if f.onSend != nil {
		if err := f.onSend(userID); err != nil {
			return err
		}
	}
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, userID)
	return nil
}

func TestRunner_Tick_GatewayErrorDoesNotPanic(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(42, 6789, "79991234567", "Иванова", time.Now())

	gw := &fakeDueGateway{
		err: errors.New("gateway down"),
		byPhone: map[string][]gateway.Patient{
			"79991234567": {{PatientID: 6789, BirthDate: "1990-01-01"}},
		},
	}
	msg := &fakeMessenger{}

	r := &Runner{Gateway: gw, Storage: store, Messenger: msg, LinkAllowlist: []int64{6789}, Allowlist: []int64{6789}, Now: func() time.Time {
		return msk(2026, time.June, 21, 10, 30)
	}}

	r.Tick(context.Background())
	r.Tick(context.Background())

	if gw.calls != 2 {
		t.Fatalf("expected 2 gateway calls, got %d", gw.calls)
	}
	if len(msg.sent) != 0 {
		t.Fatalf("expected no sends on gateway error, got %d", len(msg.sent))
	}
}

func TestRunner_Tick_NoDuplicateAfterMark(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(42, 6789, "79991234567", "Иванова", time.Now()); err != nil {
		t.Fatal(err)
	}

	now := msk(2026, time.June, 23, 10, 30)
	one := 1
	row := gateway.DueReminder{
		PlanningID:       11737097,
		PatientID:        6789,
		DoctorName:       "Смирнов Иван",
		MessengerNotify:  &one,
		BranchID:         106,
		BranchCode:       "Каширка",
		DateConsultation: "2026-06-24 10:30",
	}
	gw := &fakeDueGateway{rows: []gateway.DueReminder{row}}
	msg := &fakeMessenger{}

	r := &Runner{Gateway: gw, Storage: store, Messenger: msg, LinkAllowlist: []int64{6789}, Allowlist: []int64{6789}, Now: func() time.Time { return now }}

	r.Tick(context.Background())
	if len(msg.sent) != 1 {
		t.Fatalf("first tick: want 1 send, got %d", len(msg.sent))
	}

	msg.sent = nil
	r.Tick(context.Background())
	if len(msg.sent) != 0 {
		t.Fatalf("second tick: duplicate send %v", msg.sent)
	}
}

func TestRunner_Tick_WaitlistSkipped(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(42, 6789, "79991234567", "Иванова", time.Now()); err != nil {
		t.Fatal(err)
	}
	now := msk(2026, time.June, 23, 10, 30)
	one := 1
	row := gateway.DueReminder{
		PlanningID:       11,
		PatientID:        6789,
		Service:          "Прием терапевта",
		IsWaitlist:       true,
		MessengerNotify:  &one,
		BranchID:         106,
		DateConsultation: "2026-06-24 10:30",
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: &fakeDueGateway{rows: []gateway.DueReminder{row}}, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789}, Now: func() time.Time { return now },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 0 {
		t.Fatalf("waitlist reminder must not send, got %d", len(msg.sent))
	}
}

func TestRunner_Tick_AllowlistSkipsUnlistedPatient(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.LinkVerified(42, 6789, "79991234567", "Иванова", time.Now())
	_ = store.LinkVerified(43, 9999, "79990000000", "Другой", time.Now())

	_ = store.Link(44, 0, "79990000001", "pending_selection")

	gw := &fakeDueGateway{byPhone: map[string][]gateway.Patient{
		"79991234567": {{PatientID: 6789, BirthDate: "1990-01-01"}},
	}}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway:       gw,
		Storage:       store,
		Messenger:     msg,
		Allowlist:     []int64{6789},
		LinkAllowlist: []int64{6789},
		Now:           func() time.Time { return msk(2026, time.June, 23, 10, 30) },
	}
	r.Tick(context.Background())
	if len(gw.lastPatients) != 1 || gw.lastPatients[0] != 6789 {
		t.Fatalf("gateway patient_ids=%v", gw.lastPatients)
	}
	if len(msg.sent) != 0 {
		t.Fatalf("expected no sends, got %v", msg.sent)
	}
}

func TestRunner_RecheckStopsTheSecondReminderAfterRevoke(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(42, 6789, "79991234567", "Иванова", time.Now()); err != nil {
		t.Fatal(err)
	}
	now := msk(2026, time.June, 23, 10, 30)
	one := 1
	row := func(id int64) gateway.DueReminder {
		return gateway.DueReminder{
			PlanningID: id, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
			ApptVersion: "v1", BranchID: 106, DateConsultation: "2026-06-24 10:30",
		}
	}
	n := 0
	gw := &fakeDueGateway{rows: []gateway.DueReminder{row(11), row(12)}, onBooking: func(_ int64, live gateway.DueReminder) gateway.DueReminder {
		n++
		if n > 1 {
			live.BotConsentService = "revoked"
		}
		return live
	}}
	msg := &fakeMessenger{}
	r := &Runner{Gateway: gw, Storage: store, Messenger: msg, LinkAllowlist: []int64{6789}, Allowlist: []int64{6789}, Now: func() time.Time { return now }}
	r.Tick(context.Background())
	if len(msg.sent) != 1 {
		t.Fatalf("sent %v", msg.sent)
	}
	sent, err := store.WasReminderSent(12, "d1", 42)
	if err != nil || sent {
		t.Fatalf("second marked=%v err=%v", sent, err)
	}
}

func TestRunner_RecheckErrorDoesNotSendOrMark(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(42, 6789, "79991234567", "Иванова", time.Now()); err != nil {
		t.Fatal(err)
	}
	one := 1
	gw := &fakeDueGateway{
		bookingErr: errors.New("down"),
		rows: []gateway.DueReminder{{
			PlanningID: 11, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
			ApptVersion: "v1", BranchID: 106, DateConsultation: "2026-06-24 10:30",
		}},
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg, LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 23, 10, 30) },
	}
	r.Tick(context.Background())
	sent, err := store.WasReminderSent(11, "d1", 42)
	if err != nil || sent || len(msg.sent) != 0 {
		t.Fatalf("sent=%v marked=%v err=%v", msg.sent, sent, err)
	}
}

func TestRunner_SecondRecipientSeesTheRevokeAfterTheFirstSendFails(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(1, 6789, "79991234567", "Иванова", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.LinkVerified(2, 6789, "79991234567", "Иванова", time.Now()); err != nil {
		t.Fatal(err)
	}
	one := 1
	row := gateway.DueReminder{
		PlanningID: 11, PatientID: 6789, MessengerNotify: &one, BotConsentService: "active",
		ApptVersion: "v1", BranchID: 106, DateConsultation: "2026-06-24 10:30",
	}
	revoked := false
	gw := &fakeDueGateway{rows: []gateway.DueReminder{row}, onBooking: func(_ int64, live gateway.DueReminder) gateway.DueReminder {
		if revoked {
			live.BotConsentService = "revoked"
		}
		return live
	}}
	msg := &fakeMessenger{onSend: func(int64) error {
		revoked = true
		return errors.New("down")
	}}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg, LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 23, 10, 30) },
	}
	r.Tick(context.Background())
	marked, err := store.WasReminderSent(11, "d1", 1)
	if err != nil || marked || len(msg.sent) != 0 || gw.bookingCalls < 2 {
		t.Fatalf("check=1 sent_n=%d marked=%t bookings=%d err_class=%t", len(msg.sent), marked, gw.bookingCalls, err != nil)
	}
}

func TestProcessOne_LiveRecipientRecheckBlocksStalePhoneFamily(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer store.Close()
	// Parent linked to own adult card; minor sibling is phone-family only.
	if err := store.LinkVerified(7, 100, "79990000000", "Parent", time.Now()); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	one := 1
	row := gateway.DueReminder{
		PlanningID: 44, PatientID: 101, PatientPhone: "79990000000",
		MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	gw := &fakeDueGateway{
		rows: []gateway.DueReminder{row},
		byPhone: map[string][]gateway.Patient{
			"79990000000": {{PatientID: 101, BirthDate: "2015-01-01"}},
		},
		onBooking: func(_ int64, live gateway.DueReminder) gateway.DueReminder {
			// Fresh booking phone no longer matches the parent's verified phone.
			live.PatientPhone = "79991111111"
			return live
		},
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowAll: true, Allowlist: []int64{100, 101},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 0 {
		t.Fatalf("check=3 live_recheck_must_block sent_n=%d", len(msg.sent))
	}
}

func TestProcessOne_NotificationsDisabledAppearsDuringLiveSearch(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer store.Close()
	if err := store.LinkVerified(7, 6789, "79991234567", "A", time.Now()); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}

	var disabled atomic.Bool
	var bookingSeen atomic.Bool
	var searchBeforeBooking atomic.Int32
	var searchAfterBooking atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if disabled.Load() {
			_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[6789],"reminder_allowlist":[6789],"notifications_disabled":[6789],"revoked_patients":[]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[6789],"reminder_allowlist":[6789],"notifications_disabled":[],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	mgr := policy.NewManager(gateway.New(srv.URL, "t"), store, []int64{6789}, []int64{6789}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() || len(mgr.NotificationsDisabledIDs()) != 0 {
		t.Fatalf("check=3 ready=%t disabled_n=%d", mgr.Ready(), len(mgr.NotificationsDisabledIDs()))
	}

	one := 1
	row := gateway.DueReminder{
		PlanningID: 66, PatientID: 6789, PatientPhone: "79991234567",
		MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	gw := &fakeDueGateway{
		rows: []gateway.DueReminder{row},
		byPhone: map[string][]gateway.Patient{
			"79991234567": {{PatientID: 6789, BirthDate: "1990-01-01"}},
		},
		onBooking: func(_ int64, live gateway.DueReminder) gateway.DueReminder {
			// Flip policy only after live booking fetch — not on audience-expand SearchByPhone.
			disabled.Store(true)
			mgr.SyncOnce(context.Background())
			bookingSeen.Store(true)
			return live
		},
		onSearch: func(string) {
			if bookingSeen.Load() {
				searchAfterBooking.Add(1)
				return
			}
			searchBeforeBooking.Add(1)
		},
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg, Policy: mgr,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())

	if gw.bookingCalls < 1 || !bookingSeen.Load() {
		t.Fatalf("check=4 live_booking booking_n=%d seen=%t", gw.bookingCalls, bookingSeen.Load())
	}
	if searchBeforeBooking.Load() < 1 || searchAfterBooking.Load() < 1 {
		t.Fatalf("check=5 search_order before=%d after=%d", searchBeforeBooking.Load(), searchAfterBooking.Load())
	}
	if len(msg.sent) != 0 {
		t.Fatalf("check=6 no_send sent_n=%d", len(msg.sent))
	}
	marked, markErr := store.WasReminderSent(66, "d3", 7)
	if markErr != nil || marked {
		t.Fatalf("check=7 no_mark marked=%t err_class=%t", marked, markErr != nil)
	}
	if !PatientNotificationsDisabled(6789, mgr.NotificationsDisabledIDs()) {
		t.Fatal("check=8 policy_not_updated")
	}
}

func TestProcessOne_DirectBindingDeniedWhenCardLeavesPhone(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer store.Close()
	if err := store.LinkVerified(42, 6789, "79991234567", "A", time.Now()); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	one := 1
	row := gateway.DueReminder{
		PlanningID: 77, PatientID: 6789, PatientPhone: "79991234567",
		MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	gw := &fakeDueGateway{
		rows: []gateway.DueReminder{row},
		byPhone: map[string][]gateway.Patient{
			"79991234567": {{PatientID: 6789, BirthDate: "1990-01-01"}},
		},
	}
	gw.onBooking = func(_ int64, live gateway.DueReminder) gateway.DueReminder {
		gw.membershipGone = true
		return live
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{6789}, Allowlist: []int64{6789},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	if len(msg.sent) != 0 {
		t.Fatalf("check=3 direct_membership sent_n=%d", len(msg.sent))
	}
	marked, markErr := store.WasReminderSent(77, "d3", 42)
	if markErr != nil || marked {
		t.Fatalf("check=4 marked=%t err_class=%t", marked, markErr != nil)
	}
}

func TestTick_ExpandSearchErrorRetriesWithoutDuplicate(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer store.Close()
	if err := store.LinkVerified(7, 100, "79990000000", "A", time.Now()); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	one := 1
	row := gateway.DueReminder{
		PlanningID: 91, PatientID: 100, PatientPhone: "79990000000",
		MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	gw := &fakeDueGateway{
		rows:      []gateway.DueReminder{row},
		searchErr: errors.New("search down"),
		byPhone: map[string][]gateway.Patient{
			"79990000000": {{PatientID: 100, BirthDate: "1990-01-01"}},
		},
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{100}, Allowlist: []int64{100},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	marked, markErr := store.WasReminderSent(91, "d3", 7)
	if markErr != nil || marked || len(msg.sent) != 0 {
		t.Fatalf("check=3 marked=%t sent_n=%d err_class=%t", marked, len(msg.sent), markErr != nil)
	}
	gw.searchErr = nil
	r.Tick(context.Background())
	if len(msg.sent) != 1 {
		t.Fatalf("check=4 retry_sent_n=%d", len(msg.sent))
	}
	r.Tick(context.Background())
	marked, markErr = store.WasReminderSent(91, "d3", 7)
	if markErr != nil || !marked || len(msg.sent) != 1 {
		t.Fatalf("check=5 marked=%t sent_n=%d err_class=%t", marked, len(msg.sent), markErr != nil)
	}
}

func TestTick_AgeLookupSearchErrorSkipsWithoutMark(t *testing.T) {
	store, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer store.Close()
	const linkPhone = "79990000000"
	const apptPhone = "79990000011"
	if err := store.LinkVerified(7, 100, linkPhone, "A", time.Now()); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	one := 1
	row := gateway.DueReminder{
		PlanningID: 92, PatientID: 100, PatientPhone: apptPhone,
		MessengerNotify: &one, BotConsentService: "active",
		Service: "Терапия", DateConsultation: "2026-06-24 10:30", ApptVersion: "v1",
	}
	card := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01"}
	gw := &fakeDueGateway{
		rows: []gateway.DueReminder{row},
		byPhone: map[string][]gateway.Patient{
			linkPhone: {card},
			apptPhone: {card},
		},
		failPhoneOnce: apptPhone,
	}
	msg := &fakeMessenger{}
	r := &Runner{
		Gateway: gw, Storage: store, Messenger: msg,
		LinkAllowlist: []int64{100}, Allowlist: []int64{100},
		Now: func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())
	marked, markErr := store.WasReminderSent(92, "d3", 7)
	if markErr != nil || marked || len(msg.sent) != 0 {
		t.Fatalf("check=3 marked=%t sent_n=%d err_class=%t", marked, len(msg.sent), markErr != nil)
	}
	r.Tick(context.Background())
	if len(msg.sent) != 1 {
		t.Fatalf("check=4 retry_sent_n=%d", len(msg.sent))
	}
	r.Tick(context.Background())
	marked, markErr = store.WasReminderSent(92, "d3", 7)
	if markErr != nil || !marked || len(msg.sent) != 1 {
		t.Fatalf("check=5 marked=%t sent_n=%d err_class=%t", marked, len(msg.sent), markErr != nil)
	}
}
