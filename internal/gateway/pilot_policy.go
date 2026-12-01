package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// RevokedPatient is a dashboard revoke for MAX bot linking.
type RevokedPatient struct {
	PatientID int64  `json:"patient_id"`
	RevokedAt string `json:"revoked_at"`
}

// PilotBotPolicy is GET /api/internal/pilot/bot-policy payload (inside api success data).
type PilotBotPolicy struct {
	BotLinkAllowlist      []int64          `json:"bot_link_allowlist"`
	ReminderAllowlist     []int64          `json:"reminder_allowlist"`
	NotificationsDisabled []int64          `json:"notifications_disabled"`
	RevokedPatients       []RevokedPatient `json:"revoked_patients"`
}

// GetPilotBotPolicy loads dynamic pilot allowlists and explicit revokes from api-gateway.
// Requires HTTP 200 and positive patient_id values; otherwise returns an error without applying.
func (c *Client) GetPilotBotPolicy(ctx context.Context) (PilotBotPolicy, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/internal/pilot/bot-policy", nil)
	if err != nil {
		return PilotBotPolicy{}, wrapNet("get", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return PilotBotPolicy{}, wrapNet("get", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode != http.StatusOK {
		return PilotBotPolicy{}, &Error{Op: "get", Status: resp.StatusCode, Code: "pilot_policy_http"}
	}

	var api apiResponse
	if err := json.Unmarshal(data, &api); err != nil {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_json"}
	}
	if !api.Success {
		code := "pilot_policy_unsuccessful"
		if api.ErrorDetails != nil && api.ErrorDetails.Code != "" {
			code = api.ErrorDetails.Code
		}
		return PilotBotPolicy{}, &Error{Op: "get", Code: code}
	}
	if len(api.Data) == 0 {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_empty"}
	}

	var pol PilotBotPolicy
	if err := json.Unmarshal(api.Data, &pol); err != nil {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_json"}
	}
	if err := validatePilotBotPolicy(pol); err != nil {
		return PilotBotPolicy{}, err
	}
	return pol, nil
}

func validatePilotBotPolicy(pol PilotBotPolicy) error {
	for _, id := range pol.BotLinkAllowlist {
		if id <= 0 {
			return &Error{Op: "get", Code: "pilot_policy_invalid_id"}
		}
	}
	for _, id := range pol.ReminderAllowlist {
		if id <= 0 {
			return &Error{Op: "get", Code: "pilot_policy_invalid_id"}
		}
	}
	for _, id := range pol.NotificationsDisabled {
		if id <= 0 {
			return &Error{Op: "get", Code: "pilot_policy_invalid_id"}
		}
	}
	for _, rev := range pol.RevokedPatients {
		if rev.PatientID <= 0 {
			return &Error{Op: "get", Code: "pilot_policy_invalid_id"}
		}
	}
	return nil
}
