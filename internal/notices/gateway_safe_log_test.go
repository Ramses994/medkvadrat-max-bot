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
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

const leakToken = "LEAK-PHONE-+79995550123-OTP-SECRET-XYZ"

func TestTick_ReadyTrue_NewBookingsHTTPError_NoRawLeakInLogs(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.LinkVerified(1, 100, "79990000000", "A", time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	raw, encErr := storage.EncodeCursor("2026-06-23 10:00:00.000", 1)
	if encErr != nil {
		t.Fatal(encErr)
	}
	if err := st.SetKV(storage.BookingNoticeCursorKey, raw); err != nil {
		t.Fatal(err)
	}

	policyOK := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[]}}`
	leakBody := `{"success":false,"error_details":{"code":"` + leakToken + `","message":"fio=Секрет Секретович raw=` + leakToken + `"}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/api/internal/pilot/bot-policy"):
			_, _ = w.Write([]byte(policyOK))
		case strings.Contains(r.URL.Path, "/api/patients/search"):
			_, _ = w.Write([]byte(`{"success":true,"data":[{"patient_id":100,"birth_date":"1990-01-01"}]}`))
		case strings.Contains(r.URL.Path, "/api/notifications/new-bookings"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(leakBody))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(leakBody))
		}
	}))
	defer srv.Close()

	gw := gateway.New(srv.URL, "t")
	mgr := policy.NewManager(gw, st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("policy must be Ready")
	}

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	r := &Runner{
		Gateway: gw, Storage: st, Sender: &fakeSend{},
		Policy: mgr,
		Now:    func() time.Time { return now },
	}
	r.Tick(context.Background())

	out := buf.String()
	if !strings.Contains(out, "class=gateway_error") || !strings.Contains(out, "op=NewBookings") {
		t.Fatalf("expected safe gateway class log, got %q", out)
	}
	for _, leak := range []string{leakToken, "+79995550123", "Секрет", "OTP-SECRET", "fio="} {
		if strings.Contains(out, leak) {
			t.Fatalf("gateway payload leaked %q in %q", leak, out)
		}
	}
	if strings.Contains(out, "gateway ") && strings.Contains(out, "500") {
		t.Fatalf("raw gateway.Error text leaked: %q", out)
	}
}

func TestOutboxRecheck_BookingHTTPError_NoRawLeakInLogs(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/n2.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.LinkVerified(1, 100, "79990000000", "A", time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, reminders.MoscowLocation())
	row := consentRow(80, 100)
	seedPending(t, st, row, now)

	leakBody := `{"success":false,"error_details":{"code":"` + leakToken + `","message":"` + leakToken + `"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/api/internal/pilot/bot-policy"):
			_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[]}}`))
		default:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(leakBody))
		}
	}))
	defer srv.Close()

	gw := gateway.New(srv.URL, "t")
	mgr := policy.NewManager(gw, st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("policy must be Ready")
	}

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	r := &Runner{
		Gateway: gw, Storage: st, Sender: &fakeSend{},
		Policy: mgr,
		Now:    func() time.Time { return now },
	}
	r.flushOutbox(context.Background(), now)

	out := buf.String()
	if !strings.Contains(out, "class=gateway_error") || !strings.Contains(out, "op=BookingByPlanningID") {
		t.Fatalf("expected safe refresh log, got %q", out)
	}
	if !strings.Contains(out, "planning_id=80") || !strings.Contains(out, "patient_id=100") {
		t.Fatalf("expected safe ids, got %q", out)
	}
	for _, leak := range []string{leakToken, "+79995550123", "OTP-SECRET"} {
		if strings.Contains(out, leak) {
			t.Fatalf("gateway payload leaked %q in %q", leak, out)
		}
	}
}
