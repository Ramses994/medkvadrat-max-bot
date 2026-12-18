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

// phoneCache remembers successful SearchByPhone results for one resolution.
type phoneCache struct {
	ctx    context.Context
	search PhoneSearcher
	loaded map[string][]gateway.Patient
	known  map[string]struct{}
}

func newPhoneCache(ctx context.Context, search PhoneSearcher) *phoneCache {
	return &phoneCache{
		ctx:    ctx,
		search: search,
		loaded: map[string][]gateway.Patient{},
		known:  map[string]struct{}{},
	}
}

func (c *phoneCache) get(phone string) ([]gateway.Patient, bool, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return nil, false, nil
	}
	if _, ok := c.known[phone]; ok {
		return c.loaded[phone], true, nil
	}
	pats, ok, err := phoneMembership(c.ctx, c.search, phone)
	if err != nil || !ok {
		return pats, ok, err
	}
	c.known[phone] = struct{}{}
	c.loaded[phone] = pats
	return pats, true, nil
}

// cardPhones is the appointment phone plus extra normalized numbers on that card.
// The appointment phone stays first so the existing membership check runs before extras.
func cardPhones(pats []gateway.Patient, patientID int64, appointmentPhone string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(phone string) {
		phone = strings.TrimSpace(phone)
		if phone == "" {
			return
		}
		if _, ok := seen[phone]; ok {
			return
		}
		seen[phone] = struct{}{}
		out = append(out, phone)
	}
	add(appointmentPhone)
	for _, p := range pats {
		if int64(p.PatientID) != patientID {
			continue
		}
		for _, phone := range p.Phones {
			add(phone)
		}
	}
	return out
}

// ExpandAudienceByPhone adds every MIS card that shares a verified contact phone
// with a base audience member whose source card is still in that SearchByPhone set.
// Extra Phones on that source card are searched too, so a family card that shares
// only a secondary field is included. IDs are deduped.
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
	cache := newPhoneCache(ctx, search)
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
			pats, ok, serr := cache.get(phone)
			if serr != nil {
				log.Printf("phone family: class=gateway_error op=SearchByPhone")
				return nil, serr
			}
			if !ok || !gateway.PatientOnPhone(pats, id) {
				continue
			}
			for _, p := range pats {
				add(int64(p.PatientID))
			}
			for _, p := range pats {
				if int64(p.PatientID) != id {
					continue
				}
				for _, extra := range p.Phones {
					extraPats, eok, eerr := cache.get(extra)
					if eerr != nil {
						log.Printf("phone family: class=gateway_error op=SearchByPhone")
						return nil, eerr
					}
					if !eok {
						continue
					}
					for _, ep := range extraPats {
						add(int64(ep.PatientID))
					}
				}
			}
		}
	}
	return out, nil
}

// LookupConfirmedMinor reports whether patientID on phone is a confirmed minor via MIS search.
// A SearchByPhone error is returned so callers retry. A missing card or a non-minor birth is (false, nil).
func LookupConfirmedMinor(ctx context.Context, search PhoneSearcher, phone string, patientID int64, now time.Time) (bool, error) {
	if search == nil || patientID <= 0 {
		return false, nil
	}
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return false, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	pats, ok, err := phoneMembership(ctx, search, phone)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	for _, p := range pats {
		if int64(p.PatientID) == patientID {
			return IsConfirmedMinor(p.BirthDate, now), nil
		}
	}
	return false, nil
}

// CanReceivePatientNotice is the receive choke point for notices and reminders.
// It returns false when patientID is notifications_disabled, when the binding is
// not verified, or when phone membership fails. Callers pass the same disabled
// list the schedulers use before send.
// Direct bindings require a live verified link and the target card on the link phone.
// Family delivery requires the verified source card and the target card together
// in one SearchByPhone result — the appointment phone, or another number listed
// on the target card — then minor / orphan / mutual-forbid rules.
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
	cache := newPhoneCache(ctx, search)
	pats, ok, serr := cache.get(phone)
	if serr != nil {
		return false, serr
	}
	if !ok || !gateway.PatientOnPhone(pats, patientID) {
		return false, nil
	}
	// Shared contacts between source and target may include numbers the user is not
	// verified on. Prefer the confirmed binding phone, then keep trying other shared
	// contacts on a negative membership result. Search errors stay temporary refusals.
	for _, ph := range preferConfirmedContact(cardPhones(pats, patientID, phone), link.Phone) {
		member, mok, merr := cache.get(ph)
		if merr != nil {
			return false, merr
		}
		if !mok || !gateway.PatientOnPhone(member, link.PatientID) || !gateway.PatientOnPhone(member, patientID) {
			continue
		}
		okRecv, rerr := store.CanReceivePatientNotice(userID, patientID, ph, patientIsMinor)
		if rerr != nil {
			return false, rerr
		}
		if okRecv {
			return true, nil
		}
	}
	return false, nil
}

// preferConfirmedContact puts the user's verified binding phone first when it is among
// the shared card phones, so membership is checked against the confirmed contact before
// other shared numbers that would fail IsVerifiedOnPhone.
func preferConfirmedContact(phones []string, confirmed string) []string {
	confirmed = strings.TrimSpace(confirmed)
	if confirmed == "" || len(phones) < 2 {
		return phones
	}
	out := make([]string, 0, len(phones))
	seen := map[string]struct{}{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	add(confirmed)
	for _, p := range phones {
		add(p)
	}
	return out
}

// RecipientsForPatientNotice returns users allowed to receive notices for the card.
// Direct verified links qualify only when SearchByPhone on the link phone still
// returns the card. Phone-verified users also qualify for confirmed minors and for
// adults that have no verified MAX link of their own (orphan family card), when
// the appointment-phone SearchByPhone result, or a search of another number listed
// on that card, still contains both the target card and that user's verified source card.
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
		cache := newPhoneCache(ctx, search)
		pats, ok, serr := cache.get(phone)
		if serr != nil {
			return nil, serr
		}
		if ok && gateway.PatientOnPhone(pats, patientID) {
			for _, ph := range cardPhones(pats, patientID, phone) {
				member, mok, merr := cache.get(ph)
				if merr != nil {
					return nil, merr
				}
				if !mok || !gateway.PatientOnPhone(member, patientID) {
					continue
				}
				byPhone, err := store.VerifiedUsersByPhone(ph)
				if err != nil {
					return nil, err
				}
				for _, u := range byPhone {
					if !u.Verified() || !gateway.PatientOnPhone(member, u.PatientID) {
						continue
					}
					byUser[u.UserID] = u
				}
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
