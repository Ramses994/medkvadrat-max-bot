package reminders

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

// PhoneSearcher resolves all MIS EMR cards that share a contact phone.
type PhoneSearcher interface {
	SearchByPhone(ctx context.Context, phone string) ([]gateway.Patient, error)
}

// parseBirthDateStrict parses YYYY-MM-DD in loc. Rejects empty, short, unparseable values,
// and any non-empty trailing garbage after a valid date prefix (e.g. "2015-01-01X").
func parseBirthDateStrict(birth string, loc *time.Location) (time.Time, bool) {
	birth = strings.TrimSpace(birth)
	if len(birth) < 10 {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	prefix := birth[:10]
	if len(birth) > 10 {
		return time.Time{}, false
	}
	born, err := time.ParseInLocation("2006-01-02", prefix, loc)
	if err != nil {
		return time.Time{}, false
	}
	return born, true
}

// ageYearsFull returns whole years between born and today (calendar rule).
func ageYearsFull(born, today time.Time) int {
	age := today.Year() - born.Year()
	if today.Month() < born.Month() || (today.Month() == born.Month() && today.Day() < born.Day()) {
		age--
	}
	return age
}

// IsAdultBirth reports whether a successfully parsed birth is at least 18 years before today.
// Missing/unparseable/future birth is not adult.
func IsAdultBirth(birth string, today time.Time) bool {
	loc := today.Location()
	born, ok := parseBirthDateStrict(birth, loc)
	if !ok {
		return false
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	if born.After(today) {
		return false
	}
	return ageYearsFull(born, today) >= 18
}

// IsConfirmedMinor is true only when birth parses successfully, is not in the future,
// and the confirmed age is strictly under 18. Bad/unknown dates never expand phone-family.
func IsConfirmedMinor(birth string, today time.Time) bool {
	loc := today.Location()
	if loc == nil {
		loc = time.UTC
	}
	born, ok := parseBirthDateStrict(birth, loc)
	if !ok {
		return false
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	if born.After(today) {
		return false
	}
	age := ageYearsFull(born, today)
	return age >= 0 && age < 18
}

// phoneMembership loads SearchByPhone for one contact phone.
// Cards UI and notice delivery share gateway.PhoneMembership.
// ok is false when the phone is blank or the searcher is missing (fail closed).
// A search error is returned so callers do not treat the card as still authorized.
func phoneMembership(ctx context.Context, search PhoneSearcher, phone string) (pats []gateway.Patient, ok bool, err error) {
	return gateway.PhoneMembership(ctx, search, phone)
}

// ExpandAudienceByPhone adds every MIS card that shares a verified contact phone
// with a base audience member whose source card is still in that SearchByPhone set.
// A base card missing from a successful search is dropped and does not expand family.
// A SearchByPhone error is returned so the scheduler retries the tick; base IDs are
// not kept as a successful audience.
func ExpandAudienceByPhone(ctx context.Context, search PhoneSearcher, store *storage.Storage, base []int64, now time.Time) ([]int64, error) {
	if search == nil || store == nil || len(base) == 0 {
		out := make([]int64, len(base))
		copy(out, base)
		return out, nil
	}
	_ = now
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
	loaded := map[string][]gateway.Patient{}
	searched := map[string]struct{}{}
	for _, id := range base {
		users, err := store.UsersByPatientID(id)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			if !u.Verified() {
				continue
			}
			phone := strings.TrimSpace(u.Phone)
			if phone == "" {
				continue
			}
			if _, done := searched[phone]; !done {
				searched[phone] = struct{}{}
				pats, ok, serr := phoneMembership(ctx, search, phone)
				if serr != nil {
					log.Printf("phone family: class=gateway_error op=SearchByPhone")
					return nil, serr
				}
				if ok {
					loaded[phone] = pats
				}
			}
			pats := loaded[phone]
			if !gateway.PatientOnPhone(pats, id) {
				continue
			}
			for _, p := range pats {
				add(int64(p.PatientID))
			}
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

// CanReceivePatientNotice is the receive choke point for notices and reminders.
// It returns false when patientID is notifications_disabled, when the binding is
// not verified, or when phone membership fails. Callers pass the same disabled
// list the schedulers use before send.
// Direct bindings require a live verified link and the target card on the link phone.
// Family delivery requires that verified source card and the target card together
// in one SearchByPhone result, then minor / orphan / mutual-forbid rules.
// A search error is returned so callers retry without sending.
func CanReceivePatientNotice(ctx context.Context, search PhoneSearcher, store *storage.Storage, userID, patientID int64, patientPhone string, patientIsMinor bool, disabled []int64) (bool, error) {
	if store == nil || userID <= 0 || patientID <= 0 {
		return false, nil
	}
	if PatientNotificationsDisabled(patientID, disabled) {
		return false, nil
	}
	link, err := store.GetByUserID(userID)
	if err != nil {
		return false, err
	}
	if link == nil || !link.Verified() {
		return false, nil
	}
	if link.PatientID == patientID {
		pats, ok, serr := phoneMembership(ctx, search, link.Phone)
		if serr != nil {
			return false, serr
		}
		if !ok || !gateway.PatientOnPhone(pats, patientID) {
			return false, nil
		}
		return true, nil
	}
	phone := strings.TrimSpace(patientPhone)
	pats, ok, serr := phoneMembership(ctx, search, phone)
	if serr != nil {
		return false, serr
	}
	if !ok || !gateway.PatientOnPhone(pats, link.PatientID) || !gateway.PatientOnPhone(pats, patientID) {
		return false, nil
	}
	return store.CanReceivePatientNotice(userID, patientID, phone, patientIsMinor)
}

// RecipientsForPatientNotice returns users allowed to receive notices for the card.
// Direct verified links qualify only when SearchByPhone on the link phone still
// returns the card. Phone-verified users also qualify for confirmed minors and for
// adults that have no verified MAX link of their own (orphan family card), when
// the appointment-phone SearchByPhone result still contains both the target card
// and that user's verified source card.
// Adults claimed by another independent MAX binding stay mutual-forbid.
func RecipientsForPatientNotice(ctx context.Context, search PhoneSearcher, store *storage.Storage, patientID int64, patientPhone string, patientIsMinor bool) ([]storage.UserLink, error) {
	if store == nil || patientID <= 0 {
		return nil, nil
	}
	direct, err := store.UsersByPatientID(patientID)
	if err != nil {
		return nil, err
	}
	byUser := map[int64]storage.UserLink{}
	for _, u := range direct {
		pats, ok, serr := phoneMembership(ctx, search, u.Phone)
		if serr != nil {
			return nil, serr
		}
		if !ok || !gateway.PatientOnPhone(pats, patientID) {
			continue
		}
		byUser[u.UserID] = u
	}
	// Mutual-forbid follows the stored claim, even when that claimant failed the phone recheck.
	phoneFamily := patientIsMinor || len(direct) == 0
	phone := strings.TrimSpace(patientPhone)
	if phoneFamily && phone != "" {
		pats, ok, serr := phoneMembership(ctx, search, phone)
		if serr != nil {
			return nil, serr
		}
		if ok && gateway.PatientOnPhone(pats, patientID) {
			byPhone, err := store.VerifiedUsersByPhone(phone)
			if err != nil {
				return nil, err
			}
			for _, u := range byPhone {
				if !u.Verified() || !gateway.PatientOnPhone(pats, u.PatientID) {
					continue
				}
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
