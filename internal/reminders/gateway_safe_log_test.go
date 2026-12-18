package reminders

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
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

const leakToken = "LEAK-PHONE-+79995550123-OTP-SECRET-XYZ"

func TestTick_ReadyTrue_GatewayHTTPError_NoRawLeakInLogs(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/r.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(42, 55, "79990001122", "Hidden", time.Now()); err != nil {
		t.Fatal(err)
	}

	policyOK := `{"success":true,"data":{"bot_link_allowlist":[55],"reminder_allowlist":[55],"notifications_disabled":[],"revoked_patients":[]}}`
	dueLeak := `{"success":false,"error_details":{"code":"` + leakToken + `","message":"fio=Секрет Секретович raw=` + leakToken + `"}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/api/internal/pilot/bot-policy"):
			_, _ = w.Write([]byte(policyOK))
		case strings.Contains(r.URL.Path, "/api/patients/search"):
			_, _ = w.Write([]byte(`{"success":true,"data":[{"patient_id":55,"birth_date":"1990-01-01"}]}`))
		case strings.Contains(r.URL.Path, "/api/reminders/due"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(dueLeak))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"error_details":{"code":"` + leakToken + `"}}`))
		}
	}))
	defer srv.Close()

	gw := gateway.New(srv.URL, "t")
	mgr := policy.NewManager(gw, store, []int64{55}, []int64{55}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("policy must be Ready")
	}

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	r := &Runner{
		Gateway:   gw,
		Storage:   store,
		Messenger: &fakeMessenger{},
		Policy:    mgr,
		Now:       func() time.Time { return msk(2026, time.June, 21, 10, 30) },
	}
	r.Tick(context.Background())

	out := buf.String()
	if !strings.Contains(out, "class=gateway_error") || !strings.Contains(out, "op=DueReminders") {
		t.Fatalf("expected safe gateway class log, got %q", out)
	}
	for _, leak := range []string{leakToken, "+79995550123", "Секрет", "OTP-SECRET", "fio="} {
		if strings.Contains(out, leak) {
			t.Fatalf("gateway payload leaked %q in %q", leak, out)
		}
	}
	// Error() string of gateway.Error must not appear via %v.
	if strings.Contains(out, "gateway get") || strings.Contains(out, " 500 ") {
		t.Fatalf("raw gateway.Error text leaked: %q", out)
	}
}

func TestProcessOne_BookingRecheckHTTPError_NoRawLeakInLogs(t *testing.T) {
	store, err := storage.New(t.TempDir() + "/r2.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.LinkVerified(7, 55, "79990001122", "Hidden", time.Now()); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"success":false,"error":{"code":"` + leakToken + `","message":"` + leakToken + `"}}`))
	}))
	defer srv.Close()

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	notify := 1
	r := &Runner{
		Gateway:       gateway.New(srv.URL, "t"),
		Storage:       store,
		Messenger:     &fakeMessenger{},
		LinkAllowlist: []int64{55},
		Allowlist:     []int64{55},
	}
	r.processOne(context.Background(), &gateway.DueReminder{
		PlanningID:        901,
		PatientID:         55,
		PatientName:       "Секрет Секретович",
		DateConsultation:  "2026-06-24 10:30",
		MessengerNotify:   &notify,
		BotConsentService: "1",
		ApptVersion:       "v1",
	}, msk(2026, time.June, 21, 10, 30), MoscowLocation())

	out := buf.String()
	// SearchByPhone fails closed before the booking fetch, so the safe log is the membership error.
	if !strings.Contains(out, "class=receive_error") || !strings.Contains(out, "patient_id=55") {
		t.Fatalf("expected safe recheck log, got %q", out)
	}
	for _, leak := range []string{leakToken, "+79995550123", "Секрет", "OTP-SECRET"} {
		if strings.Contains(out, leak) {
			t.Fatalf("gateway payload leaked %q in %q", leak, out)
		}
	}
}
