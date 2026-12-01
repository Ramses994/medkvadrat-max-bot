package policy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func testStore(t *testing.T) *storage.Storage {
	t.Helper()
	st, err := storage.New(filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func policyJSON(body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
}

func TestSyncOnce_APIErrorPreservesLinks(t *testing.T) {
	st := testStore(t)
	if err := st.Link(10, 100, "79990000001", "A"); err != nil {
		t.Fatal(err)
	}
	if err := st.Link(20, 200, "79990000002", "B"); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fail", http.StatusInternalServerError)
	}))
	defer srv.Close()

	mgr := NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(20); link == nil {
		t.Fatal("link 20 should remain on API error")
	}
}

func TestSyncOnce_EmptyAllowlistPreservesLinks(t *testing.T) {
	st := testStore(t)
	if err := st.Link(10, 100, "79990000001", "A"); err != nil {
		t.Fatal(err)
	}
	if err := st.Link(20, 200, "79990000002", "B"); err != nil {
		t.Fatal(err)
	}

	srv := policyJSON(`{"success":true,"data":{"bot_link_allowlist":[],"reminder_allowlist":[],"notifications_disabled":[],"revoked_patients":[]}}`)
	defer srv.Close()

	mgr := NewManager(gateway.New(srv.URL, "t"), st, []int64{100}, []int64{100}, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(20); link == nil {
		t.Fatal("link 200 should remain when API allowlist is empty")
	}
}

func TestSyncOnce_RevokedPatientUnlinksOnlyThatID(t *testing.T) {
	st := testStore(t)
	now := time.Now().UTC()
	if err := st.LinkVerified(10, 100, "79990000001", "A", now); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkVerified(20, 200, "79990000002", "B", now); err != nil {
		t.Fatal(err)
	}
	revokedAt := now.Add(2 * time.Hour).Format(time.RFC3339)

	body := `{"success":true,"data":{"bot_link_allowlist":[100,200],"reminder_allowlist":[100,200],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + revokedAt + `"}]}}`
	srv := policyJSON(body)
	defer srv.Close()

	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(10); link != nil {
		t.Fatal("patient_id=100 should be unlinked")
	}
	if link, _ := st.GetByUserID(20); link == nil || link.PatientID != 200 {
		t.Fatal("patient_id=200 should stay linked")
	}
}

func TestSyncOnce_RevokeBeforeLinkCreatedPreserves(t *testing.T) {
	st := testStore(t)
	now := time.Now().UTC()
	if err := st.LinkVerified(10, 100, "79990000001", "A", now); err != nil {
		t.Fatal(err)
	}
	revokedAt := now.Add(-2 * time.Hour).Format(time.RFC3339)

	body := `{"success":true,"data":{"bot_link_allowlist":[100],"reminder_allowlist":[100],"notifications_disabled":[],"revoked_patients":[{"patient_id":100,"revoked_at":"` + revokedAt + `"}]}}`
	srv := policyJSON(body)
	defer srv.Close()

	mgr := NewManager(gateway.New(srv.URL, "t"), st, nil, nil, false)
	mgr.SyncOnce(context.Background())

	if link, _ := st.GetByUserID(10); link == nil {
		t.Fatal("link should remain when revoked_at is before created_at")
	}
}