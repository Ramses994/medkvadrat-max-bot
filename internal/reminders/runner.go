package reminders

import (
	"context"
	"log"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/policy"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/servicefilter"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

const apptTimeLayout = "2006-01-02 15:04"

const d3Lead = 72 * time.Hour

// Messenger sends a reminder to a MAX user (cold delivery by user_id).
type Messenger interface {
	SendToUser(ctx context.Context, userID int64, text string, planningID int64, apptVersion string) error
}

// DueGateway fetches upcoming appointments from api-gateway.
type DueGateway interface {
	DueReminders(ctx context.Context, from, to time.Time, patientIDs []int64) ([]gateway.DueReminder, error)
	BookingByPlanningID(ctx context.Context, planningID int64) (gateway.BookingSnapshot, error)
	SearchByPhone(ctx context.Context, phone string) ([]gateway.Patient, error)
}

type Runner struct {
	Gateway       DueGateway
	Storage       *storage.Storage
	Messenger     Messenger
	Allowlist     []int64
	LinkAllowlist []int64
	LinkAllowAll  bool
	Policy        *policy.Manager
	ServiceFilter *servicefilter.Filter // nil → built-in defaults
	Now           func() time.Time
}

func (r *Runner) serviceFilter() servicefilter.Filter {
	if r.ServiceFilter == nil {
		return servicefilter.Default()
	}
	return *r.ServiceFilter
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now().In(MoscowLocation())
}

// Tick fetches due appointments and sends reminders for this cycle.
func (r *Runner) Tick(ctx context.Context) {
	now := r.now()
	from := now
	to := now.Add(d3Lead + MaxGrace)

	linked, err := r.Storage.DistinctPatientIDs()
	if err != nil {
		log.Printf("reminders: class=storage_error op=DistinctPatientIDs")
		return
	}
	var base []int64
	if r.Policy != nil {
		base = r.Policy.AudienceForReminders(linked)
	} else {
		linkAllow := r.LinkAllowlist
		if r.LinkAllowAll {
			linkAllow = linked
		}
		base = ReminderAudience(linked, linkAllow, r.Allowlist)
	}
	targetPatients, err := ExpandAudienceByPhone(ctx, r.Gateway, r.Storage, base, now)
	if err != nil {
		// Search failed closed. Do not mark reminders sent; the next tick retries the window.
		log.Printf("reminders: class=gateway_error op=ExpandAudienceByPhone")
		return
	}
	if r.Policy != nil && r.Policy.Ready() {
		targetPatients = FilterDisabledPatients(targetPatients, r.Policy.NotificationsDisabledIDs())
	}
	if len(targetPatients) == 0 {
		return
	}

	appointments, err := r.Gateway.DueReminders(ctx, from, to, targetPatients)
	if err != nil {
		log.Printf("reminders: class=gateway_error op=DueReminders")
		return
	}

	loc := MoscowLocation()
	for i := range appointments {
		r.processOne(ctx, &appointments[i], now, loc)
	}
}

func (r *Runner) processOne(ctx context.Context, appt *gateway.DueReminder, now time.Time, loc *time.Location) {
	var activeUserID int64
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("reminders: class=panic planning_id=%d patient_id=%d user_id=%d", appt.PlanningID, appt.PatientID, activeUserID)
			_ = rec
		}
	}()

	apptTime, err := time.ParseInLocation(apptTimeLayout, appt.DateConsultation, loc)
	if err != nil {
		log.Printf("reminders: class=date_consultation_parse_failed planning_id=%d", appt.PlanningID)
		return
	}

	kinds := DueKinds(apptTime, now)
	if len(kinds) == 0 {
		return
	}

	if r.Policy != nil && r.Policy.Ready() && PatientNotificationsDisabled(appt.PatientID, r.Policy.NotificationsDisabledIDs()) {
		log.Printf("skip planning=%d patient=%d reason=notifications_disabled", appt.PlanningID, appt.PatientID)
		return
	}

	patientIsMinor, err := LookupConfirmedMinor(ctx, r.Gateway, appt.PatientPhone, appt.PatientID, now)
	if err != nil {
		log.Printf("reminders: class=receive_error op=LookupConfirmedMinor patient_id=%d", appt.PatientID)
		return
	}
	users, err := RecipientsForPatientNotice(ctx, r.Gateway, r.Storage, appt.PatientID, appt.PatientPhone, patientIsMinor)
	if err != nil {
		log.Printf("reminders: class=receive_error op=RecipientsForPatientNotice patient_id=%d", appt.PatientID)
		return
	}
	if len(users) == 0 {
		return
	}

	if !CanNotify(appt.MessengerNotify, appt.BotConsentService, appt.NoSMSNotify, appt.IsWaitlist) {
		log.Printf("skip planning=%d reason=consent", appt.PlanningID)
		return
	}
	if r.serviceFilter().ExcludedID(appt.Service, appt.ServiceID) {
		log.Printf("skip planning=%d patient=%d reason=excluded_service", appt.PlanningID, appt.PatientID)
		return
	}

	text := FormatMessage(appt.PatientName, appt.BranchID, appt.BranchCode, appt.DoctorName, appt.Service, apptTime)

	for _, kind := range kinds {
		for _, u := range users {
			activeUserID = u.UserID
			sent, err := r.Storage.WasReminderSent(appt.PlanningID, string(kind), u.UserID)
			if err != nil {
				log.Printf("reminders: class=storage_error op=WasReminderSent planning_id=%d user_id=%d", appt.PlanningID, u.UserID)
				continue
			}
			if sent {
				continue
			}
			linked, err := CanReceivePatientNotice(ctx, r.Gateway, r.Storage, u.UserID, appt.PatientID, appt.PatientPhone, patientIsMinor, r.disabledIDs())
			if err != nil {
				log.Printf("reminders: class=receive_error op=CanReceive user_id=%d planning_id=%d", u.UserID, appt.PlanningID)
				continue
			}
			if !linked {
				continue
			}
			live, err := r.Gateway.BookingByPlanningID(ctx, appt.PlanningID)
			if err != nil {
				log.Printf("reminders: class=gateway_error op=BookingByPlanningID planning_id=%d user_id=%d patient_id=%d", appt.PlanningID, u.UserID, appt.PatientID)
				continue
			}
			if live.Cancelled || live.Status != 0 || live.PatientID != appt.PatientID || live.ApptVersion != appt.ApptVersion ||
				!CanNotify(live.MessengerNotify, live.BotConsentService, live.NoSMSNotify, live.IsWaitlist) {
				log.Printf("skip planning=%d user=%d reason=recheck", appt.PlanningID, u.UserID)
				continue
			}
			if r.serviceFilter().ExcludedID(live.Service, live.ServiceID) {
				log.Printf("skip planning=%d patient=%d reason=excluded_service", appt.PlanningID, appt.PatientID)
				continue
			}
			// Fresh recipient rights from live booking, including direct-link phone membership.
			liveMinor, err := LookupConfirmedMinor(ctx, r.Gateway, live.PatientPhone, live.PatientID, now)
			if err != nil {
				log.Printf("reminders: class=receive_error op=LookupConfirmedMinor planning_id=%d user_id=%d", live.PlanningID, u.UserID)
				continue
			}
			okRecv, err := CanReceivePatientNotice(ctx, r.Gateway, r.Storage, u.UserID, live.PatientID, live.PatientPhone, liveMinor, r.disabledIDs())
			if err != nil {
				log.Printf("reminders: class=receive_error op=CanReceiveLive user_id=%d planning_id=%d", u.UserID, live.PlanningID)
				continue
			}
			if !okRecv {
				if PatientNotificationsDisabled(live.PatientID, r.disabledIDs()) {
					log.Printf("skip planning=%d patient=%d reason=notifications_disabled", live.PlanningID, live.PatientID)
					continue
				}
				log.Printf("skip planning=%d user=%d reason=recipient_stale", live.PlanningID, u.UserID)
				continue
			}
			if err := r.Messenger.SendToUser(ctx, u.UserID, text, appt.PlanningID, appt.ApptVersion); err != nil {
				log.Printf("reminders: class=send_failed user_id=%d planning_id=%d", u.UserID, appt.PlanningID)
				continue
			}
			if err := r.Storage.MarkReminderSent(appt.PlanningID, string(kind), u.UserID); err != nil {
				log.Printf("reminders: class=storage_error op=MarkReminderSent planning_id=%d user_id=%d", appt.PlanningID, u.UserID)
			}
		}
	}
}

// disabledIDs is the notifications_disabled list once policy is ready.
// CanReceivePatientNotice uses the same list and returns false when the patient is on it.
func (r *Runner) disabledIDs() []int64 {
	if r == nil || r.Policy == nil || !r.Policy.Ready() {
		return nil
	}
	return r.Policy.NotificationsDisabledIDs()
}

// Start runs the reminder ticker until ctx is cancelled.
func Start(ctx context.Context, tick time.Duration, runner *Runner) {
	if tick <= 0 {
		tick = 5 * time.Minute
	}
	ticker := time.NewTicker(tick)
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

type maxMessenger struct {
	c *maxclient.Client
}

func (m maxMessenger) SendToUser(ctx context.Context, userID int64, text string, planningID int64, apptVersion string) error {
	rows := ConfirmationKeyboard(planningID, apptVersion)
	return m.c.SendMessageWithKeyboard(ctx, userID, true, text, rows)
}

func NewMaxMessenger(c *maxclient.Client) Messenger {
	return maxMessenger{c: c}
}
