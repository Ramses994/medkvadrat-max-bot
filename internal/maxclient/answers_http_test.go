package maxclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnswerCallback_HTTPCases(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		wantKind string
		wantSt   int
	}{
		{"ok", 200, `{"success":true}`, "", 0},
		{"success false", 200, `{"success":false,"message":"rate"}`, "max_api_4xx", 200},
		{"429", 429, `{"ok":false}`, "max_api_4xx", 429},
		{"500", 500, `oops`, "max_api_5xx", 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := &Client{token: "t", http: srv.Client()}
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/answers", strings.NewReader("{}"))
			err := c.do(req, nil)
			if tc.wantKind == "" {
				if err != nil {
					t.Fatalf("err=%v", err)
				}
				return
			}
			var ae *APIError
			if !errors.As(err, &ae) || ae.Kind != tc.wantKind || ae.Status != tc.wantSt {
				t.Fatalf("err=%v want kind=%s status=%d", err, tc.wantKind, tc.wantSt)
			}
			if strings.Contains(err.Error(), "rate") || strings.Contains(err.Error(), "oops") {
				t.Fatalf("raw upstream body leaked into error: %v", err)
			}
		})
	}
}
