package gateway

import (
	"context"
	"errors"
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

func TestGetPilotBotPolicy_ExplicitEmptyListsOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"bot_link_allowlist":[],"reminder_allowlist":[],"notifications_disabled":[],"revoked_patients":[]}}`))
	}))
	defer srv.Close()
	pol, err := New(srv.URL, "t").GetPilotBotPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pol.BotLinkAllowlist == nil || pol.ReminderAllowlist == nil || pol.NotificationsDisabled == nil || pol.RevokedPatients == nil {
		t.Fatalf("explicit empty lists must decode: %+v", pol)
	}
	if len(pol.BotLinkAllowlist) != 0 || len(pol.RevokedPatients) != 0 {
		t.Fatalf("want empty lists, got %+v", pol)
	}
}

func TestGetPilotBotPolicy_NullOrEmptyDataRejected(t *testing.T) {
	cases := []struct {
		name string
		body string
		code string
	}{
		{"null", `{"success":true,"data":null}`, "pilot_policy_empty"},
		{"empty_object", `{"success":true,"data":{}}`, "pilot_policy_empty"},
		{"missing_data", `{"success":true}`, "pilot_policy_empty"},
		{"incomplete", `{"success":true,"data":{"bot_link_allowlist":[]}}`, "pilot_policy_incomplete"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := New(srv.URL, "t").GetPilotBotPolicy(context.Background())
			var ge *Error
			if !errors.As(err, &ge) || ge.Code != tc.code {
				t.Fatalf("err=%v want code=%s", err, tc.code)
			}
		})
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