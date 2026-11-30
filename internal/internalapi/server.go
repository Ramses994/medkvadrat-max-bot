package internalapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// Messenger sends a cold message to a MAX user by user_id.
type Messenger interface {
	SendToUser(ctx context.Context, userID int64, text string) error
}

// LinkStore looks up confirmed MAX bindings by phone.
type LinkStore interface {
	VerifiedByPhone(phone string) (*Link, error)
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
	Phone      string `json:"phone"`
	Code       string `json:"code"`
	TTLSeconds int    `json:"ttl_seconds"`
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

func (s *Server) deliver(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized")
		return
	}
	var body deliverBody
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "Невалидный JSON")
		return
	}
	phone := strings.TrimSpace(body.Phone)
	code := strings.TrimSpace(body.Code)
	if phone == "" || code == "" {
		writeErr(w, http.StatusBadRequest, "VALIDATION", "phone и code обязательны")
		return
	}
	ttl := body.TTLSeconds
	if ttl <= 0 {
		ttl = 300
	}

	link, err := s.Store.VerifiedByPhone(phone)
	if err != nil {
		s.logf("otp deliver lookup failed: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "Внутренняя ошибка")
		return
	}
	if link == nil || link.UserID <= 0 {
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
	if err := s.Messenger.SendToUser(sendCtx, link.UserID, text); err != nil {
		s.logf("otp deliver send failed user=%d: %v", link.UserID, err)
		writeErr(w, http.StatusBadGateway, "MAX_UNAVAILABLE", "MAX временно недоступен")
		return
	}
	s.logf("otp deliver sent user=%d patient_id=%d", link.UserID, link.PatientID)
	writeOK(w, map[string]any{"delivered": true})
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
	return strings.TrimSpace(h[len(pfx):]) == s.Token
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
		Success: false,
		Error:   msg,
		ErrorDetails: &errorDetails{Code: code, Message: msg},
	})
}

func writeJSON(w http.ResponseWriter, status int, v envelope) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
