package internalapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
)

type memStore struct {
	links []Link
	err   error
	got   []int64
}

func (m *memStore) VerifiedLinksByPhone(_ string, allowed []int64) ([]Link, error) {
	m.got = append([]int64(nil), allowed...)
	if m.err != nil {
		return nil, m.err
	}
	return append([]Link(nil), m.links...), nil
}

type memMsg struct {
	userIDs []int64
	text    string
	err     error
	errFor  map[int64]error
	calls   int
}

func (m *memMsg) SendToUser(_ context.Context, userID int64, text string) error {
	m.calls++
	m.userIDs = append(m.userIDs, userID)
	m.text = text
	if m.errFor != nil {
		if err, ok := m.errFor[userID]; ok {
			return err
		}
	}
	return m.err
}

func TestDeliver_Unauthorized(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"79990000000","code":"123456","allowed_patient_ids":[1]}`))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDeliver_WrongToken(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{links: []Link{{UserID: 1, PatientID: 1}}}, Messenger: &memMsg{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"7999","code":"1","allowed_patient_ids":[1]}`))
	req.Header.Set("Authorization", "Bearer wrongtok")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestDeliver_NotLinked(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"79990000000","code":"123456","ttl_seconds":300,"allowed_patient_ids":[10]}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Error != "MAX_NOT_LINKED" {
		t.Fatalf("body=%s err=%v", w.Body.String(), err)
	}
}

func TestDeliver_EmptyAllowed(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"7999","code":"1","allowed_patient_ids":[]}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestDeliver_Success(t *testing.T) {
	msg := &memMsg{}
	store := &memStore{links: []Link{{UserID: 42, PatientID: 10, Phone: "79990000000"}}}
	srv := &Server{Token: "secret", Store: store, Messenger: msg}
	body, _ := json.Marshal(deliverBody{Phone: "79990000000", Code: "654321", TTLSeconds: 300, AllowedPatientIDs: []int64{10, 20}})
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("check=1 status=%d", w.Code)
	}
	if msg.calls != 1 || len(msg.userIDs) != 1 || msg.userIDs[0] != 42 || !strings.Contains(msg.text, "654321") {
		t.Fatalf("check=2 sends=%d", msg.calls)
	}
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("check=3 decode_class=%t", err != nil)
	}
	if env.Data["delivered"] != true || env.Data["patient_id"].(float64) != 10 || env.Data["user_id"].(float64) != 42 {
		t.Fatalf("check=4 primary_mismatch")
	}
	ids, _ := env.Data["patient_ids"].([]any)
	if len(ids) != 1 || ids[0].(float64) != 10 {
		t.Fatalf("check=5 ids_n=%d", len(ids))
	}
	if strings.Contains(w.Body.String(), "654321") {
		t.Fatal("response must not echo the code")
	}
}

func TestDeliver_MultiBindingChooser(t *testing.T) {
	msg := &memMsg{}
	store := &memStore{links: []Link{
		{UserID: 42, PatientID: 10, Phone: "79990000000"},
		{UserID: 43, PatientID: 20, Phone: "79990000000"},
	}}
	srv := &Server{Token: "secret", Store: store, Messenger: msg}
	body, _ := json.Marshal(deliverBody{Phone: "79990000000", Code: "111222", TTLSeconds: 300, AllowedPatientIDs: []int64{10, 20, 99}})
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("check=1 status=%d", w.Code)
	}
	if msg.calls != 2 {
		t.Fatalf("check=2 sends=%d", msg.calls)
	}
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("check=3 decode_class=%t", err != nil)
	}
	// Top-level patient_ids must stay scoped to one recipient — never merge user_ids.
	ids, _ := env.Data["patient_ids"].([]any)
	if len(ids) != 1 || ids[0].(float64) != 10 {
		t.Fatalf("check=4 primary_ids_n=%d", len(ids))
	}
	if env.Data["patient_id"].(float64) != 10 || env.Data["user_id"].(float64) != 42 {
		t.Fatalf("check=5 primary_mismatch")
	}
	dels, _ := env.Data["deliveries"].([]any)
	if len(dels) != 2 {
		t.Fatalf("check=6 deliveries_n=%d", len(dels))
	}
}

func TestBindings_GroupsByUser(t *testing.T) {
	store := &memStore{links: []Link{
		{UserID: 42, PatientID: 10, Phone: "79990000000"},
		{UserID: 42, PatientID: 11, Phone: "79990000000"},
		{UserID: 43, PatientID: 20, Phone: "79990000000"},
	}}
	srv := &Server{Token: "secret", Store: store, Messenger: &memMsg{}}
	body, _ := json.Marshal(bindingsBody{Phone: "79990000000", AllowedPatientIDs: []int64{10, 11, 20}})
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/bindings", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("check=1 status=%d", w.Code)
	}
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("check=2 decode_class=%t", err != nil)
	}
	binds, _ := env.Data["bindings"].([]any)
	if len(binds) != 2 {
		t.Fatalf("check=3 bindings_n=%d", len(binds))
	}
}

func TestDeliver_PartialSendKeepsSuccessfulBindings(t *testing.T) {
	msg := &memMsg{errFor: map[int64]error{
		43: &maxclient.APIError{Kind: "max_api_5xx", Status: 503},
	}}
	store := &memStore{links: []Link{
		{UserID: 42, PatientID: 10, Phone: "79990000000"},
		{UserID: 43, PatientID: 20, Phone: "79990000000"},
	}}
	srv := &Server{Token: "secret", Store: store, Messenger: msg}
	body, _ := json.Marshal(deliverBody{Phone: "79990000000", Code: "111222", TTLSeconds: 300, AllowedPatientIDs: []int64{10, 20}})
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("check=1 status=%d", w.Code)
	}
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("check=2 decode_class=%t", err != nil)
	}
	ids, _ := env.Data["patient_ids"].([]any)
	if len(ids) != 1 || ids[0].(float64) != 10 {
		t.Fatalf("check=3 ids_n=%d", len(ids))
	}
	if env.Data["patient_id"].(float64) != 10 || env.Data["user_id"].(float64) != 42 {
		t.Fatalf("check=4 primary_mismatch")
	}
}

func TestDeliver_BodyTooLarge(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	// Known field with a huge value so MaxBytesReader trips (not DisallowUnknownFields / short syntax).
	huge := []byte(`{"phone":"` + strings.Repeat("1", maxDeliverBodyBytes) + `","code":"1","allowed_patient_ids":[1]}`)
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", bytes.NewReader(huge))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d body=%s len=%d", w.Code, w.Body.String(), len(huge))
	}
}

func TestDeliver_TrailingJSON(t *testing.T) {
	srv := &Server{Token: "secret", Store: &memStore{}, Messenger: &memMsg{}}
	raw := `{"phone":"7999","code":"1","allowed_patient_ids":[1]}{"x":1}`
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(raw))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDeliver_SendFailDoesNotLogRawMessage(t *testing.T) {
	var buf bytes.Buffer
	srv := &Server{
		Token:     "secret",
		Store:     &memStore{links: []Link{{UserID: 42, PatientID: 10}}},
		Messenger: &memMsg{err: &maxclient.APIError{Kind: "max_api_5xx", Status: 503}},
		Log:       log.New(&buf, "", 0),
	}
	req := httptest.NewRequest(http.MethodPost, "/internal/otp/deliver", strings.NewReader(`{"phone":"7999","code":"secret-otp","allowed_patient_ids":[10]}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d", w.Code)
	}
	out := buf.String()
	if strings.Contains(out, "secret-otp") || strings.Contains(out, "raw message") {
		t.Fatalf("log leaked: %s", out)
	}
	if !strings.Contains(out, "class=max_api_5xx") || !strings.Contains(out, "user_id=42") {
		t.Fatalf("log=%s", out)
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

func TestClassifySendError(t *testing.T) {
	kind, st := classifySendError(&maxclient.APIError{Kind: "max_api_4xx", Status: 400})
	if kind != "max_api_4xx" || st != 400 {
		t.Fatalf("%s %d", kind, st)
	}
	kind, _ = classifySendError(context.DeadlineExceeded)
	if kind != "max_timeout" {
		t.Fatalf("%s", kind)
	}
	kind, _ = classifySendError(errors.New("other"))
	if kind != "max_network_error" {
		t.Fatalf("%s", kind)
	}
	_ = io.EOF
}
