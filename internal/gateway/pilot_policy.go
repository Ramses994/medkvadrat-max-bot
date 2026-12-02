package gateway

import (
	"bytes"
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

var pilotBotPolicyRequiredKeys = []string{
	"bot_link_allowlist",
	"reminder_allowlist",
	"notifications_disabled",
	"revoked_patients",
}

// GetPilotBotPolicy loads dynamic pilot allowlists and explicit revokes from api-gateway.
// Requires HTTP 200, a complete data object with all policy fields, and positive patient_id values.
// data null / {} / incomplete objects are rejected so callers keep the previous snapshot.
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
	pol, err := decodePilotBotPolicyData(api.Data)
	if err != nil {
		return PilotBotPolicy{}, err
	}
	if err := validatePilotBotPolicy(pol); err != nil {
		return PilotBotPolicy{}, err
	}
	return pol, nil
}

func decodePilotBotPolicyData(raw json.RawMessage) (PilotBotPolicy, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_empty"}
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_json"}
	}
	if len(keys) == 0 {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_empty"}
	}
	for _, k := range pilotBotPolicyRequiredKeys {
		if _, ok := keys[k]; !ok {
			return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_incomplete"}
		}
	}
	var pol PilotBotPolicy
	if err := json.Unmarshal(raw, &pol); err != nil {
		return PilotBotPolicy{}, &Error{Op: "get", Code: "pilot_policy_json"}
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
