package gateway

import "context"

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
func (c *Client) GetPilotBotPolicy(ctx context.Context) (PilotBotPolicy, error) {
	var pol PilotBotPolicy
	if err := c.get(ctx, "/api/internal/pilot/bot-policy", &pol); err != nil {
		return PilotBotPolicy{}, err
	}
	return pol, nil
}