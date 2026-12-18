package notices

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/policy"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/reminders"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/servicefilter"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

const (
	tickEvery   = 60 * time.Second
	minLead     = 3 * time.Hour
	pageLimit   = 200
	maxAudience = 500
	maxAttempts = 8
	apptLayout  = "2006-01-02 15:04"
)

type Gateway interface {
	NewBookings(ctx context.Context, patientIDs []int64, cursor *gateway.BookingCursor, limit int) (gateway.NewBookingsPage, error)
	BookingByPlanningID(ctx context.Context, planningID int64) (gateway.BookingSnapshot, error)
	SearchByPhone(ctx context.Context, phone string) ([]gateway.Patient, error)
}

type Sender interface {
	SendText(ctx context.Context, userID int64, text string) error
}

type Runner struct {
	Gateway       Gateway
	Storage       *storage.Storage
	Sender        Sender
	LinkAllow     []int64
	LinkAllowAll  bool
	ReminderAllow []int64
	Policy        *policy.Manager
	ServiceFilter *servicefilter.Filter // nil → built-in defaults
	Now           func() time.Time
	Linked        func(userID, patientID int64) (bool, error)
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now().In(reminders.MoscowLocation())
}

func (r *Runner) linkAllow(linked []int64) []int64 {
	if r.LinkAllowAll {
		return linked
	}
	return r.LinkAllow
}

func (r *Runner) serviceFilter() servicefilter.Filter {
	if r.ServiceFilter == nil {
		return servicefilter.Default()
	}
	return *r.ServiceFilter
}

func (r *Runner) Tick(ctx context.Context) {
	now := r.now()
	linked, err := r.Storage.DistinctPatientIDs()
	if err != nil {
		log.Printf("booking notice: class=storage_error op=DistinctPatientIDs")
		r.flushOutbox(ctx, now)
		return
	}
	var base []int64
	if r.Policy != nil {
		base = r.Policy.AudienceForBookings(linked)
	} else {
		base = reminders.BookingAudience(linked, r.linkAllow(linked), r.ReminderAllow)
	}
	targets, err := reminders.ExpandAudienceByPhone(ctx, r.Gateway, r.Storage, base, now)
	if err != nil {
		log.Printf("booking notice: class=gateway_error op=ExpandAudienceByPhone")
		r.flushOutbox(ctx, now)
		return
	}
	if r.Policy != nil && r.Policy.Ready() {
		targets = reminders.FilterDisabledPatients(targets, r.Policy.NotificationsDisabledIDs())
	}
	if len(targets) == 0 {
		r.flushOutbox(ctx, now)
		return
	}
	if len(targets) > maxAudience {
		log.Printf("WARNING: booking notice audience %d exceeds 500 — cycle skipped", len(targets))
		r.flushOutbox(ctx, now)
		return
	}

	raw, err := r.Storage.GetKV(storage.BookingNoticeCursorKey)
	if err != nil {
		log.Printf("booking notice: class=storage_error op=GetKV")
		r.flushOutbox(ctx, now)
		return
	}
	if raw == "" {
		cur, _ := storage.EncodeCursor(now.Format("2006-01-02 15:04:05.000"), 0)
		if err := r.Storage.SetKV(storage.BookingNoticeCursorKey, cur); err != nil {
			log.Printf("booking notice: class=storage_error op=SetKV")
		}
		r.flushOutbox(ctx, now)
		return
	}

	sf := r.serviceFilter()
	cursor := parseCursor(raw)
	for {
		page, err := r.Gateway.NewBookings(ctx, targets, cursor, pageLimit)
		if err != nil {
			log.Printf("booking notice: class=gateway_error op=NewBookings")
			r.flushOutbox(ctx, now)
			return
		}
		var items []storage.OutboxItem
		for _, row := range page.Items {
			if r.Policy != nil && r.Policy.Ready() && reminders.PatientNotificationsDisabled(row.PatientID, r.Policy.NotificationsDisabledIDs()) {
				log.Printf("booking notice skipped planning=%d patient=%d reason=notifications_disabled", row.PlanningID, row.PatientID)
				continue
			}
			if sf.ExcludedID(row.Service, row.ServiceID) {
				log.Printf("booking notice skipped planning=%d patient=%d reason=excluded_service", row.PlanningID, row.PatientID)
				continue
			}
			patientIsMinor, err := reminders.LookupConfirmedMinor(ctx, r.Gateway, row.PatientPhone, row.PatientID, now)
			if err != nil {
				log.Printf("booking notice: class=receive_error op=LookupConfirmedMinor patient_id=%d", row.PatientID)
				// Keep the NewBookings cursor on the last committed page so this planning is retried.
				r.flushOutbox(ctx, now)
				return
			}
			users, err := reminders.RecipientsForPatientNotice(ctx, r.Gateway, r.Storage, row.PatientID, row.PatientPhone, patientIsMinor)
			if err != nil {
				log.Printf("booking notice: class=receive_error op=RecipientsForPatientNotice patient_id=%d", row.PatientID)
				// Keep the NewBookings cursor on the last committed page so this planning is retried.
				// Earlier outbox rows stay unique on (planning_id, user_id).
				r.flushOutbox(ctx, now)
				return
			}
			if len(users) == 0 {
				continue
			}
			for _, u := range users {
				items = append(items, storage.OutboxItem{
					PlanningID:       row.PlanningID,
					PatientID:        row.PatientID,
					UserID:           u.UserID,
					BranchID:         row.BranchID,
					BranchCode:       row.BranchCode,
					DoctorName:       row.DoctorName,
					Service:          row.Service,
					DateConsultation: row.DateConsultation,
					MessengerNotify:  row.MessengerNotify,
					NoSMSNotify:      row.NoSMSNotify,
					IsWaitlist:       row.IsWaitlist,
					ApptVersion:      row.ApptVersion,
				})
			}
		}
		next := raw
		if page.NextCursor != nil {
			next, _ = storage.EncodeCursor(page.NextCursor.CreatedAt, page.NextCursor.PlanningID)
			cursor = page.NextCursor
		}
		if err := r.Storage.EnqueueNoticesAndCursor(items, next, now); err != nil {
			log.Printf("booking notice: class=storage_error op=EnqueueNotices")
			r.flushOutbox(ctx, now)
			return
		}
		raw = next
		if !page.HasMore {
			break
		}
	}

	r.flushOutbox(ctx, now)
}

func (r *Runner) flushOutbox(ctx context.Context, now time.Time) {
	items, err := r.Storage.DueOutbox(now, 100)
	if err != nil {
		log.Printf("booking notice: class=storage_error op=DueOutbox")
		return
	}
	loc := reminders.MoscowLocation()
	for i := range items {
		r.sendOutbox(ctx, &items[i], now, loc)
	}
}

func (r *Runner) sendOutbox(ctx context.Context, it *storage.OutboxItem, now time.Time, loc *time.Location) {
	if it.Attempts >= maxAttempts {
		log.Printf("booking notice dropped planning=%d user_id=%d reason=attempts", it.PlanningID, it.UserID)
		_ = r.Storage.MarkOutboxDroppedAttempts(it.PlanningID, it.UserID, it.Attempts, "attempts")
		return
	}
	if !it.CreatedAt.IsZero() && now.UTC().Sub(it.CreatedAt) >= 24*time.Hour {
		log.Printf("booking notice dropped planning=%d user_id=%d reason=expired", it.PlanningID, it.UserID)
		_ = r.Storage.MarkOutboxDropped(it.PlanningID, it.UserID, "expired")
		return
	}
	if appt, err := time.ParseInLocation(apptLayout, it.DateConsultation, loc); err == nil && appt.Sub(now) < minLead {
		log.Printf("booking notice dropped planning=%d user_id=%d reason=too_late", it.PlanningID, it.UserID)
		_ = r.Storage.MarkOutboxDropped(it.PlanningID, it.UserID, "too_late")
		return
	}
	if r.Policy != nil && !r.Policy.Ready() {
		// Soft-defer without burning attempt budget until the first valid policy snapshot.
		_ = r.Storage.MarkOutboxRetry(it.PlanningID, it.UserID, it.Attempts, now)
		return
	}
	reason, retry, patientName := r.outboxRecheck(ctx, it, now, loc)
	if retry {
		r.failAttempt(it, now)
		return
	}
	if reason != "" {
		log.Printf("booking notice dropped planning=%d user_id=%d patient_id=%d reason=%s", it.PlanningID, it.UserID, it.PatientID, reason)
		_ = r.Storage.MarkOutboxDropped(it.PlanningID, it.UserID, reason)
		return
	}
	appt, _ := time.ParseInLocation(apptLayout, it.DateConsultation, loc)
	text := reminders.FormatBookingNotice(patientName, it.BranchID, it.BranchCode, it.DoctorName, it.Service, appt)
	if err := r.Sender.SendText(ctx, it.UserID, text); err != nil {
		log.Printf("booking notice: class=send_failed planning_id=%d patient_id=%d user_id=%d", it.PlanningID, it.PatientID, it.UserID)
		r.failAttempt(it, now)
		return
	}
	if err := r.Storage.MarkOutboxSent(it.PlanningID, it.UserID); err != nil {
		log.Printf("booking notice: class=storage_error op=MarkOutboxSent planning_id=%d user_id=%d", it.PlanningID, it.UserID)
		return
	}
	log.Printf("booking notice sent planning=%d patient=%d user_id=%d", it.PlanningID, it.PatientID, it.UserID)
}

func (r *Runner) failAttempt(it *storage.OutboxItem, now time.Time) {
	n := it.Attempts + 1
	if n >= maxAttempts {
		log.Printf("booking notice dropped planning=%d user_id=%d reason=attempts", it.PlanningID, it.UserID)
		_ = r.Storage.MarkOutboxDroppedAttempts(it.PlanningID, it.UserID, n, "attempts")
		return
	}
	_ = r.Storage.MarkOutboxRetry(it.PlanningID, it.UserID, n, now.Add(backoff(n)))
}

func (r *Runner) canReceive(ctx context.Context, userID, patientID int64, patientPhone string, now time.Time) (bool, error) {
	if r.Linked != nil {
		return r.Linked(userID, patientID)
	}
	minor, err := reminders.LookupConfirmedMinor(ctx, r.Gateway, patientPhone, patientID, now)
	if err != nil {
		return false, err
	}
	return reminders.CanReceivePatientNotice(ctx, r.Gateway, r.Storage, userID, patientID, patientPhone, minor, r.disabledIDs())
}

// disabledIDs is the notifications_disabled list once policy is ready.
// CanReceivePatientNotice returns false for those patients; outboxRecheck still
// records the drop reason before send.
func (r *Runner) disabledIDs() []int64 {
	if r == nil || r.Policy == nil || !r.Policy.Ready() {
		return nil
	}
	return r.Policy.NotificationsDisabledIDs()
}

func (r *Runner) outboxRecheck(ctx context.Context, it *storage.OutboxItem, now time.Time, loc *time.Location) (reason string, retry bool, patientName string) {
	if r.Policy != nil && r.Policy.Ready() && reminders.PatientNotificationsDisabled(it.PatientID, r.Policy.NotificationsDisabledIDs()) {
		return "notifications_disabled", false, ""
	}
	live, err := r.Gateway.BookingByPlanningID(ctx, it.PlanningID)
	if err != nil {
		var ge *gateway.Error
		if errors.As(err, &ge) && ge.Status == 404 {
			return "cancelled", false, ""
		}
		log.Printf("booking notice: class=gateway_error op=BookingByPlanningID planning_id=%d patient_id=%d user_id=%d", it.PlanningID, it.PatientID, it.UserID)
		return "", true, ""
	}
	if r.Policy != nil && r.Policy.Ready() && reminders.PatientNotificationsDisabled(it.PatientID, r.Policy.NotificationsDisabledIDs()) {
		return "notifications_disabled", false, ""
	}
	ok, err := r.canReceive(ctx, it.UserID, it.PatientID, live.PatientPhone, now)
	if err != nil {
		log.Printf("booking notice: class=receive_error op=CanReceive planning_id=%d user_id=%d", it.PlanningID, it.UserID)
		return "", true, ""
	}
	if !ok {
		return "unlinked", false, ""
	}
	if !r.noticeAudienceOK(it.UserID, it.PatientID) {
		return "not_allowed", false, ""
	}
	if live.Cancelled || live.Status != 0 {
		return "cancelled", false, ""
	}
	if live.PatientID != it.PatientID {
		return "changed", false, ""
	}
	if live.ApptVersion != it.ApptVersion {
		return "changed", false, ""
	}
	if !reminders.CanNotify(live.MessengerNotify, live.BotConsentService, live.NoSMSNotify, live.IsWaitlist) {
		return "consent", false, ""
	}
	if r.serviceFilter().ExcludedID(live.Service, live.ServiceID) {
		return "excluded_service", false, ""
	}
	appt, err := time.ParseInLocation(apptLayout, live.DateConsultation, loc)
	if err != nil {
		return "changed", false, ""
	}
	if appt.Sub(now) < minLead {
		return "too_late", false, ""
	}
	it.BranchID = live.BranchID
	it.BranchCode = live.BranchCode
	it.DoctorName = live.DoctorName
	it.Service = live.Service
	it.DateConsultation = live.DateConsultation
	return "", false, live.PatientName
}

// noticeAudienceOK allows the booking patient when it is on the allowlists,
// or when the recipient's own linked card is allowlisted (phone-family minor notices).
// notifications_disabled on the booking card always wins over another card's allow.
func (r *Runner) noticeAudienceOK(userID, patientID int64) bool {
	if r.Policy != nil && r.Policy.Ready() && reminders.PatientNotificationsDisabled(patientID, r.Policy.NotificationsDisabledIDs()) {
		return false
	}
	if r.Policy != nil {
		if len(r.Policy.AudienceForBookings([]int64{patientID})) > 0 {
			return true
		}
		link, err := r.Storage.GetByUserID(userID)
		if err != nil || link == nil {
			return false
		}
		return len(r.Policy.AudienceForBookings([]int64{link.PatientID})) > 0
	}
	if len(reminders.BookingAudience([]int64{patientID}, r.linkAllow([]int64{patientID}), r.ReminderAllow)) > 0 {
		return true
	}
	link, err := r.Storage.GetByUserID(userID)
	if err != nil || link == nil || link.PatientID <= 0 {
		return false
	}
	return len(reminders.BookingAudience([]int64{link.PatientID}, r.linkAllow([]int64{link.PatientID}), r.ReminderAllow)) > 0
}

func backoff(attempts int) time.Duration {
	switch attempts {
	case 1:
		return time.Minute
	case 2:
		return 5 * time.Minute
	case 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

func parseCursor(raw string) *gateway.BookingCursor {
	var c gateway.BookingCursor
	if err := json.Unmarshal([]byte(raw), &c); err != nil || c.CreatedAt == "" {
		return nil
	}
	return &c
}

func Start(ctx context.Context, runner *Runner) {
	ticker := time.NewTicker(tickEvery)
	defer ticker.Stop()
	runner.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runner.Tick(ctx)
		}
	}
}
