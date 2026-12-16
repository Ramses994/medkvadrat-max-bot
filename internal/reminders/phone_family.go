package reminders

import (
	"context"
	"strings"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

// PhoneSearcher resolves all MIS EMR cards that share a contact phone.
type PhoneSearcher interface {
	SearchByPhone(ctx context.Context, phone string) ([]gateway.Patient, error)
}

// ExpandAudienceByPhone adds every MIS patient that shares a verified contact phone
// with any base audience member. Bot notices/reminders use this; LK OTP ACL does not.
func ExpandAudienceByPhone(ctx context.Context, search PhoneSearcher, store *storage.Storage, base []int64) ([]int64, error) {
	if search == nil || store == nil || len(base) == 0 {
		out := make([]int64, len(base))
		copy(out, base)
		return out, nil
	}
	seen := map[int64]struct{}{}
	var out []int64
	add := func(id int64) {
		if id <= 0 {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range base {
		add(id)
	}
	phones := map[string]struct{}{}
	for _, id := range base {
		users, err := store.UsersByPatientID(id)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			p := strings.TrimSpace(u.Phone)
			if p != "" {
				phones[p] = struct{}{}
			}
		}
	}
	for phone := range phones {
		pats, err := search.SearchByPhone(ctx, phone)
		if err != nil {
			// Soft-fail per phone: keep the base audience so notice/reminder ticks continue.
			continue
		}
		for _, p := range pats {
			add(int64(p.PatientID))
		}
	}
	return out, nil
}

// RecipientsForPatientNotice unions users linked to the card and users verified on its phone.
func RecipientsForPatientNotice(store *storage.Storage, patientID int64, patientPhone string) ([]storage.UserLink, error) {
	if store == nil {
		return nil, nil
	}
	byUser := map[int64]storage.UserLink{}
	direct, err := store.UsersByPatientID(patientID)
	if err != nil {
		return nil, err
	}
	for _, u := range direct {
		byUser[u.UserID] = u
	}
	phone := strings.TrimSpace(patientPhone)
	if phone != "" {
		byPhone, err := store.VerifiedUsersByPhone(phone)
		if err != nil {
			return nil, err
		}
		for _, u := range byPhone {
			byUser[u.UserID] = u
		}
	}
	out := make([]storage.UserLink, 0, len(byUser))
	for _, u := range byUser {
		out = append(out, u)
	}
	return out, nil
}
