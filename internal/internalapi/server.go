package internalapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

const maxDeliverBodyBytes = 8192

// Messenger sends a cold message to a MAX user by user_id.
type Messenger interface {
	SendToUser(ctx context.Context, userID int64, text string) error
}

// LinkStore looks up confirmed MAX bindings by phone within an allowlist of patients.
type LinkStore interface {
	// VerifiedLinksByPhone returns every confirmed link for phone whose patient_id is in allowed.
	// Order: verified_at DESC, user_id DESC.
	VerifiedLinksByPhone(phone string, allowedPatientIDs []int64) ([]Link, error)
}

// Link is the subset of a verified user_links row needed for OTP delivery.
type Link struct {
	UserID    int64
	PatientID int64
	Phone     string
}

// Server is the internal HTTP API for api-gateway → bot OTP delivery.
type Server struct {
	Token     string
	Store     LinkStore
	Messenger Messenger
	Log       *log.Logger
}

type deliverBody struct {
	Phone             string  `json:"phone"`
	Code              string  `json:"code"`
	TTLSeconds        int     `json:"ttl_seconds"`
	AllowedPatientIDs []int64 `json:"allowed_patient_ids"`
}

type bindingsBody struct {
	Phone             string  `json:"phone"`
	AllowedPatientIDs []int64 `json:"allowed_patient_ids"`
}

type envelope struct {
	Success      bool           `json:"success"`
	Error        string         `json:"error,omitempty"`
	ErrorDetails *errorDetails  `json:"error_details,omitempty"`
	Data         map[string]any `json:"data,omitempty"`
}

type errorDetails struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Handler returns the mux for tests and ListenAndServe.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.healthz(w, r)
	})
	mux.HandleFunc("/internal/otp/deliver", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.deliver(w, r)
	})
	mux.HandleFunc("/internal/otp/bindings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.bindings(w, r)
	})
	return mux
}

// ListenAndServe runs until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		<-errCh
		return nil
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func groupLinksByUser(links []Link) (order []int64, byUser map[int64]*userBatch) {
	order = make([]int64, 0, len(links))
	byUser = map[int64]*userBatch{}
	for _, link := range links {
		if link.UserID <= 0 || link.PatientID <= 0 {
			continue
		}
		b, ok := byUser[link.UserID]
		if !ok {
			b = &userBatch{userID: link.UserID}
			byUser[link.UserID] = b
			order = append(order, link.UserID)
		}
		dup := false
		for _, id := range b.patientIDs {
			if id == link.PatientID {
				dup = true
				break
			}
		}
		if !dup {
			b.patientIDs = append(b.patientIDs, link.PatientID)
		}
	}
	return order, byUser
}

type userBatch struct {
	userID     int64
	patientIDs []int64
}

func (s *Server) bindings(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDeliverBodyBytes)
	var body bindingsBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "VALIDATION", "Тело запроса слишком большое")
			return
		}
		writeErr(w, http.StatusBadRequest, "VALIDATION", "Невалидный JSON")
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "Лишние данные после JSON")
		return
	}
	phone := strings.TrimSpace(body.Phone)
	allowed := normalizeAllowedIDs(body.AllowedPatientIDs)
	if phone == "" || len(allowed) == 0 {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "phone и allowed_patient_ids обязательны")
		return
	}
	links, err := s.Store.VerifiedLinksByPhone(phone, allowed)
	if err != nil {
		s.logf("otp bindings lookup failed class=storage_error")
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "Внутренняя ошибка")
		return
	}
	order, byUser := groupLinksByUser(links)
	if len(order) == 0 {
		writeErr(w, http.StatusNotFound, "MAX_NOT_LINKED", "Нет подтверждённой привязки MAX")
		return
	}
	out := make([]map[string]any, 0, len(order))
	for _, uid := range order {
		b := byUser[uid]
		out = append(out, map[string]any{
			"user_id":     b.userID,
			"patient_ids": append([]int64(nil), b.patientIDs...),
		})
	}
	writeOK(w, map[string]any{"bindings": out})
}

func (s *Server) deliver(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxDeliverBodyBytes)
	var body deliverBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, "VALIDATION", "Тело запроса слишком большое")
			return
		}
		writeErr(w, http.StatusBadRequest, "VALIDATION", "Невалидный JSON")
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "Лишние данные после JSON")
		return
	}

	phone := strings.TrimSpace(body.Phone)
	code := strings.TrimSpace(body.Code)
	if phone == "" || code == "" {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "phone и code обязательны")
		return
	}
	allowed := normalizeAllowedIDs(body.AllowedPatientIDs)
	if len(allowed) == 0 {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "allowed_patient_ids обязателен")
		return
	}
	ttl := body.TTLSeconds
	if ttl <= 0 {
		ttl = 300
	}

	links, err := s.Store.VerifiedLinksByPhone(phone, allowed)
	if err != nil {
		s.logf("otp deliver lookup failed class=storage_error")
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "Внутренняя ошибка")
		return
	}
	if len(links) == 0 || links[0].UserID <= 0 {
		writeErr(w, http.StatusNotFound, "MAX_NOT_LINKED", "Нет подтверждённой привязки MAX")
		return
	}

	minutes := (ttl + 59) / 60
	if minutes < 1 {
		minutes = 1
	}
	text := fmt.Sprintf(
		"Код входа в личный кабинет: %s\nДействует %d мин. Никому не сообщайте этот код.",
		code, minutes,
	)

	sendCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// Group by recipient. Never merge cards of different user_id into one confirmation list.
	order, byUser := groupLinksByUser(links)
	if len(order) == 0 {
		writeErr(w, http.StatusNotFound, "MAX_NOT_LINKED", "Нет подтверждённой привязки MAX")
		return
	}

	type delivery struct {
		UserID     int64   `json:"user_id"`
		PatientIDs []int64 `json:"patient_ids"`
	}
	deliveries := make([]delivery, 0, len(order))
	var primaryUser int64
	var primaryPatient int64
	var primaryIDs []int64
	failures := 0
	for _, uid := range order {
		b := byUser[uid]
		if err := s.Messenger.SendToUser(sendCtx, b.userID, text); err != nil {
			kind, status := classifySendError(err)
			s.logf("otp deliver send failed class=%s status=%d user_id=%d patient_id=%d", kind, status, b.userID, b.patientIDs[0])
			failures++
			continue
		}
		ids := append([]int64(nil), b.patientIDs...)
		deliveries = append(deliveries, delivery{UserID: b.userID, PatientIDs: ids})
		if primaryUser == 0 {
			primaryUser = b.userID
			primaryPatient = b.patientIDs[0]
			primaryIDs = ids
		}
	}
	if len(deliveries) == 0 {
		if failures > 0 {
			writeErr(w, http.StatusBadGateway, "MAX_UNAVAILABLE", "MAX временно недоступен")
			return
		}
		writeErr(w, http.StatusNotFound, "MAX_NOT_LINKED", "Нет подтверждённой привязки MAX")
		return
	}
	// Top-level patient_ids stay scoped to one recipient (primary). Other recipients are
	// listed only under deliveries — API must issue independent codes per user_id.
	s.logf("otp deliver sent user_id=%d patient_id=%d recipients=%d send_failures=%d", primaryUser, primaryPatient, len(deliveries), failures)
	writeOK(w, map[string]any{
		"delivered":   true,
		"patient_id":  primaryPatient,
		"patient_ids": primaryIDs,
		"user_id":     primaryUser,
		"deliveries":  deliveries,
	})
}

func normalizeAllowedIDs(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	seen := map[int64]struct{}{}
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *Server) authorized(r *http.Request) bool {
	if s.Token == "" {
		return false
	}
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	const pfx = "Bearer "
	if !strings.HasPrefix(h, pfx) {
		return false
	}
	got := strings.TrimSpace(h[len(pfx):])
	if got == "" {
		return false
	}
	a := []byte(got)
	b := []byte(s.Token)
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Printf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func writeOK(w http.ResponseWriter, data map[string]any) {
	writeJSON(w, http.StatusOK, envelope{Success: true, Data: data})
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, envelope{
		Success:      false,
		Error:        code,
		ErrorDetails: &errorDetails{Code: code, Message: msg},
	})
}

func writeJSON(w http.ResponseWriter, status int, v envelope) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
