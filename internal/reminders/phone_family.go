package reminders

import (
	"context"
	"strings"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

// PhoneSearcher resolves all MIS EMR cards that share a contact phone.
type PhoneSearcher interface {
	SearchByPhone(ctx context.Context, phone string) ([]gateway.Patient, error)
}

// IsAdultBirth reports whether birth (YYYY-MM-DD) is at least 18 years before today.
// Missing/unparseable birth is not adult.
func IsAdultBirth(birth string, today time.Time) bool {
	birth = strings.TrimSpace(birth)
	if len(birth) < 10 {
		return false
	}
	loc := today.Location()
	if loc == nil {
		loc = time.UTC
	}
	born, err := time.ParseInLocation("2006-01-02", birth[:10], loc)
	if err != nil {
		return false
	}
	age := today.Year() - born.Year()
	if today.Month() < born.Month() || (today.Month() == born.Month() && today.Day() < born.Day()) {
		age--
	}
	return age >= 18
}

// IsConfirmedMinor is true only when birth is present and the patient is under 18.
// Unknown age does not grant phone-family notice rights.
func IsConfirmedMinor(birth string, today time.Time) bool {
	birth = strings.TrimSpace(birth)
	if len(birth) < 10 {
		return false
	}
	return !IsAdultBirth(birth, today)
}

// ExpandAudienceByPhone adds confirmed-minor MIS cards that share a verified contact phone
// with any base audience member. Other adults are never pulled in by phone alone.
func ExpandAudienceByPhone(ctx context.Context, search PhoneSearcher, store *storage.Storage, base []int64, now time.Time) ([]int64, error) {
	if search == nil || store == nil || len(base) == 0 {
		out := make([]int64, len(base))
		copy(out, base)
		return out, nil
	}
	if now.IsZero() {
		now = time.Now()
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
			if !IsConfirmedMinor(p.BirthDate, now) {
				continue
			}
			add(int64(p.PatientID))
		}
	}
	return out, nil
}

// LookupConfirmedMinor reports whether patientID on phone is a confirmed minor via MIS search.
func LookupConfirmedMinor(ctx context.Context, search PhoneSearcher, phone string, patientID int64, now time.Time) bool {
	if search == nil || patientID <= 0 {
		return false
	}
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	pats, err := search.SearchByPhone(ctx, phone)
	if err != nil {
		return false
	}
	for _, p := range pats {
		if int64(p.PatientID) == patientID {
			return IsConfirmedMinor(p.BirthDate, now)
		}
	}
	return false
}

// RecipientsForPatientNotice returns users allowed to receive notices for the card.
// Direct verified links always qualify. Phone-verified users qualify only for confirmed minors
// (family EMR), never for other adults by shared contact alone.
func RecipientsForPatientNotice(store *storage.Storage, patientID int64, patientPhone string, patientIsMinor bool) ([]storage.UserLink, error) {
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
	if patientIsMinor {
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
	}
	out := make([]storage.UserLink, 0, len(byUser))
	for _, u := range byUser {
		out = append(out, u)
	}
	return out, nil
}

// FilterDisabledPatients drops notifications_disabled IDs. Nil/empty skip leaves ids unchanged.
func FilterDisabledPatients(ids, disabled []int64) []int64 {
	if len(ids) == 0 || len(disabled) == 0 {
		return ids
	}
	blocked := map[int64]struct{}{}
	for _, id := range disabled {
		if id > 0 {
			blocked[id] = struct{}{}
		}
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := blocked[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}

// PatientNotificationsDisabled reports whether patientID is on the disabled list.
func PatientNotificationsDisabled(patientID int64, disabled []int64) bool {
	if patientID <= 0 {
		return false
	}
	for _, id := range disabled {
		if id == patientID {
			return true
		}
	}
	return false
}
