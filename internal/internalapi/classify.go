package internalapi

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
)

// classifySendError maps a messenger error to a log-safe class and optional HTTP status.
func classifySendError(err error) (kind string, status int) {
	if err == nil {
		return "unknown", 0
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "max_timeout", 0
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "max_timeout", 0
	}
	var ae *maxclient.APIError
	if errors.As(err, &ae) {
		return ae.Kind, ae.Status
	}
	msg := err.Error()
	if strings.Contains(msg, "MAX API ") {
		// Legacy "MAX API 4xx" without typed error.
		parts := strings.Fields(msg)
		if len(parts) >= 3 {
			if st, e := strconv.Atoi(parts[2]); e == nil {
				if st >= 500 {
					return "max_api_5xx", st
				}
				if st >= 400 {
					return "max_api_4xx", st
				}
			}
		}
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return "max_network_error", 0
	}
	return "max_network_error", 0
}
