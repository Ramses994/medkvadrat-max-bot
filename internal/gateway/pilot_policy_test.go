package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetPilotBotPolicy_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/pilot/bot-policy" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("auth=%q", got)
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[100,200],"reminder_allowlist":[100],"notifications_disabled":[300],"revoked_patients":[{"patient_id":400,"revoked_at":"2026-01-01T00:00:00Z"}]}}`))
	}))
	defer srv.Close()

	pol, err := New(srv.URL, "test-token").GetPilotBotPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pol.BotLinkAllowlist) != 2 || pol.BotLinkAllowlist[0] != 100 {
		t.Fatalf("bot_link=%v", pol.BotLinkAllowlist)
	}
	if len(pol.RevokedPatients) != 1 || pol.RevokedPatients[0].PatientID != 400 {
		t.Fatalf("revoked=%v", pol.RevokedPatients)
	}
}

func TestGetPilotBotPolicy_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, err := New(srv.URL, "t").GetPilotBotPolicy(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
}