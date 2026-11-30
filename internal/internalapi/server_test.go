package internalapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type memStore struct {
	link *Link
	err  error
}

func (m *memStore) VerifiedByPhone(string) (*Link, error) { return m.link, m.err }

type memMsg struct {
	userID int64
	text   string
	err    error
	calls  int
}

func (m *memMsg) SendToUser(_ context.Context, userID int64, text string) error {
	m.calls++
	m.userID = userID
	m.text = text
	return m.err
}

func TestDeliver_Unauthorized(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"79990000000","code":"123456"}`))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDeliver_NotLinked(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"79990000000","code":"123456","ttl_seconds":300}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.ErrorDetails == nil || env.ErrorDetails.Code != "MAX_NOT_LINKED" {
		t.Fatalf("body=%s err=%v", w.Body.String(), err)
	}
}

func TestDeliver_Success(t *testing.T) {
	msg := &memMsg{}
	srv := &Server{
		Token:     "secret",
		Store:     &memStore{link: &Link{UserID: 42, PatientID: 10, Phone: "79990000000"}},
		Messenger: msg,
	}
	body, _ := json.Marshal(deliverBody{Phone: "79990000000", Code: "654321", TTLSeconds: 300})
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if msg.calls != 1 || msg.userID != 42 || !strings.Contains(msg.text, "654321") {
		t.Fatalf("send=%+v", msg)
	}
	if strings.Contains(w.Body.String(), "654321") {
		t.Fatal("response must not echo the code")
	}
}

func TestDeliver_SendFail(t *testing.T) {
	srv := &Server{
		Token:     "secret",
		Store:     &memStore{link: &Link{UserID: 42, PatientID: 10}},
		Messenger: &memMsg{err: errors.New("max down")},
	}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"7999","code":"1"}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestHealthz(t *testing.T) {
	srv := &Server{Token: "secret"}
	req := httptest.NewRequest(http.MethodGet, "/internal/healthz", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
	}
}
