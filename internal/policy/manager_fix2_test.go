package policy

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/handlers"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/linkallow"
)

func TestSyncOnce_EmptyAllowlistRevokesLastDashboardOnly(t *testing.T) {
	st := testStore(t)
	now := time.Now().UTC()
	if err := st.LinkVerified(10, 100, "79990000001", "A", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkVerified(20, 200, "79990000002", "B", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	revokedAt := now.Format(time.RFC3339Nano)
	body := `{"success":true,"data":{"bot_link_allowlist":[],"reminder_allowlist":[],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + revokedAt + `"}]}}`
	srv := policyJSON(body)
	defer srv.Close()
	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(10); link != nil {
		t.Fatal("revoked last dashboard participant must unlink")
	}
	if link, _ := st.GetByUserID(20); link == nil || link.PatientID != 200 {
		t.Fatal("other links must remain when allowlist is empty")
	}
	if !mgr.Ready() {
		t.Fatal("empty allowlist is still a valid snapshot")
	}
}

func TestSyncOnce_RevokeRFC3339NanoWithinSameSecond(t *testing.T) {
	st := testStore(t)
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	// Bind at .100ms within the second.
	if err := st.LinkVerified(10, 100, "79990000001", "A", base.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	link, _ := st.GetByUserID(10)
	if link == nil || link.BoundAtNS == 0 {
		t.Fatal("expected bound_at_ns")
	}
	// Revoke at .50ms — before bind → keep. Then revoke at .200ms — after bind → unlink.
	early := base.Add(50 * time.Millisecond).Format(time.RFC3339Nano)
	bodyEarly := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + early + `"}]}}`
	srv1 := policyJSON(bodyEarly)
	mgr := NewManager(gateway.New(srv1.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())
	srv1.Close()
	if link, _ := st.GetByUserID(10); link == nil {
		t.Fatal("early nano revoke must not unlink")
	}

	late := base.Add(200 * time.Millisecond).Format(time.RFC3339Nano)
	bodyLate := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + late + `"}]}}`
	srv2 := policyJSON(bodyLate)
	defer srv2.Close()
	mgr = NewManager(gateway.New(srv2.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())
	if link, _ := st.GetByUserID(10); link != nil {
		t.Fatal("later nano revoke within same second must unlink")
	}
}

func TestAudienceBlockedUntilFirstSnapshot(t *testing.T) {
	st := testStore(t)
	mgr := NewManager(gateway.New("http://127.0.0.1:1", "t"), st, []int64{100}, []int64{100}, false)
	if mgr.Ready() {
		t.Fatal("not ready before sync")
	}
	if got := mgr.AudienceForBookings([]int64{100}); len(got) != 0 {
		t.Fatalf("must block audience before snapshot: %v", got)
	}
	body := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[100],"revoked_patients":[]}}`
	srv := policyJSON(body)
	defer srv.Close()
	mgr = NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("ready after snapshot")
	}
	if got := mgr.AudienceForBookings([]int64{100}); len(got) != 0 {
		t.Fatalf("notifications_disabled must empty audience: %v", got)
	}
}

func TestSyncOnce_ShrunkAllowlistDoesNotMassUnlink(t *testing.T) {
	st := testStore(t)
	now := time.Now().UTC()
	if err := st.LinkVerified(10, 100, "79990000001", "A", now); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkVerified(20, 200, "79990000002", "B", now); err != nil {
		t.Fatal(err)
	}
	// Snapshot keeps only 100 — 200 must stay linked without revoked_patients.
	body := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[]}}`
	srv := policyJSON(body)
	defer srv.Close()

	mgr := NewManager(gateway.New(srv.URL, "t"), st, []int64{100, 200}, []int64{100, 200}, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(20); link == nil || link.PatientID != 200 {
		t.Fatal("patient_id=200 must remain without explicit revoke")
	}
	if link, _ := st.GetByUserID(10); link == nil {
		t.Fatal("patient_id=100 must remain")
	}
}

func TestSyncOnce_RebindAfterRevokePreservesNewLink(t *testing.T) {
	st := testStore(t)
	old := time.Now().UTC().Add(-time.Hour)
	if err := st.LinkVerified(10, 100, "79990000001", "A", old); err != nil {
		t.Fatal(err)
	}
	revokedAt := time.Now().UTC().Add(-time.Minute)

	// Concurrent-ish: rebind to new generation after revoke timestamp.
	if err := st.LinkVerified(10, 100, "79990000001", "A", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	body := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + revokedAt.Format(time.RFC3339) + `"}]}}`
	srv := policyJSON(body)
	defer srv.Close()
	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(10); link == nil {
		t.Fatal("rebound link must survive older revoke")
	}
}

func TestSyncOnce_PatientSwitchDuringRevoke(t *testing.T) {
	st := testStore(t)
	old := time.Now().UTC().Add(-time.Hour)
	if err := st.LinkVerified(10, 100, "79990000001", "A", old); err != nil {
		t.Fatal(err)
	}
	revokedAt := time.Now().UTC().Add(-time.Minute)
	// User rebound to another patient after revoke time.
	if err := st.LinkVerified(10, 200, "79990000001", "B", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	body := `{"success":true,"data":{"bot_link_allowlist":[100,200],"reminder_allowlist":[100,200],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + revokedAt.Format(time.RFC3339) + `"}]}}`
	srv := policyJSON(body)
	defer srv.Close()
	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())

	link, _ := st.GetByUserID(10)
	if link == nil || link.PatientID != 200 {
		t.Fatalf("expected patient 200 after switch, got %+v", link)
	}
}

func TestSyncOnce_SensitiveRevokedAtNotLogged(t *testing.T) {
	st := testStore(t)
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)

	secret := "+79991234567-otp-654321"
	body := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + secret + `"}]}}`
	srv := policyJSON(body)
	defer srv.Close()
	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())

	out := buf.String()
	if strings.Contains(out, secret) || strings.Contains(out, "79991234567") || strings.Contains(out, "654321") {
		t.Fatalf("sensitive revoked_at leaked into logs: %q", out)
	}
	if !strings.Contains(out, "pilot_policy_parse_failed") {
		t.Fatalf("expected parse class in logs, got %q", out)
	}
}

func TestLinkAllowGetRaceWithPolicyPublish(t *testing.T) {
	st := testStore(t)
	srv := policyJSON(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[]}}`)
	defer srv.Close()
	mgr := NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	h := &handlers.Handler{LinkAllowGet: mgr.LinkAllowSet, LinkAllow: linkallow.New([]int64{100})}

	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			mgr.SyncOnce(context.Background())
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = h.LinkAllowGet().Allowed(100)
			select {
			case <-ctx.Done():
				return
			default:
			}
		}
	}()
	wg.Wait()
}

func TestSyncOnce_NullOrEmptyDataKeepsNotReady(t *testing.T) {
	st := testStore(t)
	for _, body := range []string{
		`{"success":true,"data":null}`,
		`{"success":true,"data":{}}`,
	} {
		body := body
		t.Run(body, func(t *testing.T) {
			srv := policyJSON(body)
			defer srv.Close()
			mgr := NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
			mgr.SyncOnce(context.Background())
			if mgr.Ready() {
				t.Fatal("invalid data must not mark Ready")
			}
			if got := mgr.AudienceForBookings([]int64{100}); len(got) != 0 {
				t.Fatalf("sends must stay blocked before valid snapshot: %v", got)
			}
			if got := mgr.NotificationsDisabledIDs(); got != nil {
				t.Fatalf("no notifications_disabled without snapshot: %v", got)
			}
		})
	}
}

func TestSyncOnce_NullOrEmptyDataPreservesPreviousSnapshot(t *testing.T) {
	st := testStore(t)
	var body atomicBody
	body.set(`{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[100],"revoked_patients":[]}}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body.get()))
	}))
	defer srv.Close()

	mgr := NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("expected Ready after valid snapshot")
	}
	disabled := mgr.NotificationsDisabledIDs()
	if len(disabled) != 1 || disabled[0] != 100 {
		t.Fatalf("notifications_disabled=%v", disabled)
	}
	if got := mgr.AudienceForBookings([]int64{100}); len(got) != 0 {
		t.Fatalf("disabled patient must stay out of audience: %v", got)
	}

	for _, bad := range []string{
		`{"success":true,"data":null}`,
		`{"success":true,"data":{}}`,
	} {
		body.set(bad)
		mgr.SyncOnce(context.Background())
		if !mgr.Ready() {
			t.Fatalf("Ready must stay true after invalid data %s", bad)
		}
		got := mgr.NotificationsDisabledIDs()
		if len(got) != 1 || got[0] != 100 {
			t.Fatalf("after %s notifications_disabled=%v want [100]", bad, got)
		}
		if aud := mgr.AudienceForBookings([]int64{100}); len(aud) != 0 {
			t.Fatalf("after %s audience must remain filtered: %v", bad, aud)
		}
	}
}

func TestSyncOnce_ExplicitEmptyListsAccepted(t *testing.T) {
	st := testStore(t)
	srv := policyJSON(`{"success":true,"data":{"bot_link_allowlist":[],"reminder_allowlist":[],"notifications_disabled":[],"revoked_patients":[]}}`)
	defer srv.Close()
	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())
	if !mgr.Ready() {
		t.Fatal("explicit empty lists are a valid snapshot")
	}
	if got := mgr.NotificationsDisabledIDs(); len(got) != 0 {
		t.Fatalf("notifications_disabled=%v", got)
	}
}

type atomicBody struct {
	mu sync.Mutex
	s  string
}

func (b *atomicBody) set(s string) {
	b.mu.Lock()
	b.s = s
	b.mu.Unlock()
}

func (b *atomicBody) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.s
}

func TestGetPilotBotPolicy_Non200Rejected(t *testing.T) {
	for _, code := range []int{http.StatusCreated, http.StatusAccepted, http.StatusNoContent, http.StatusBadRequest} {
		code := code
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(code)
				if code != http.StatusNoContent {
					_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[1],"reminder_allowlist":[1],"notifications_disabled":[],"revoked_patients":[]}}`))
				}
			}))
			defer srv.Close()
			_, err := gateway.New(srv.URL, "t").GetPilotBotPolicy(context.Background())
			if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestGetPilotBotPolicy_InvalidIDsRejected(t *testing.T) {
	srv := policyJSON(`{"success":true,"data":{"bot_link_allowlist":[0,-1],"reminder_allowlist":[1],"notifications_disabled":[],"revoked_patients":[]}}`)
	defer srv.Close()
	_, err := gateway.New(srv.URL, "t").GetPilotBotPolicy(context.Background())
	if err == nil {
		t.Fatal("expected invalid id error")
	}
}
