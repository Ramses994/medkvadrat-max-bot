package policy

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/linkallow"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

// Fetcher loads pilot bot policy from api-gateway.
type Fetcher interface {
	GetPilotBotPolicy(ctx context.Context) (gateway.PilotBotPolicy, error)
}

// Manager keeps the last valid pilot policy snapshot and merged effective allowlists.
type Manager struct {
	mu sync.RWMutex

	fetcher Fetcher
	store   *storage.Storage

	envLink     []int64
	envReminder []int64
	linkAll     bool

	snapshot *gateway.PilotBotPolicy

	// publishedLink is an immutable snapshot for handlers (race-safe).
	publishedLink atomic.Value // linkallow.Set

	OnLinkAllow func(linkallow.Set)
}

func NewManager(fetcher Fetcher, store *storage.Storage, envLink, envReminder []int64, linkAll bool) *Manager {
	m := &Manager{
		fetcher:     fetcher,
		store:       store,
		envLink:     envLink,
		envReminder: envReminder,
		linkAll:     linkAll,
	}
	m.publishedLink.Store(m.effectiveLinkLocked())
	return m
}

func (m *Manager) LinkAllowSet() linkallow.Set {
	if v := m.publishedLink.Load(); v != nil {
		if s, ok := v.(linkallow.Set); ok {
			return s
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.effectiveLinkLocked()
}

func (m *Manager) ReminderAllowIDs() []int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var fromPolicy []int64
	if m.snapshot != nil {
		fromPolicy = m.snapshot.ReminderAllowlist
	}
	return linkallow.UnionIDs(m.envReminder, fromPolicy)
}

func (m *Manager) NotificationsDisabledIDs() []int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.snapshot == nil {
		return nil
	}
	return append([]int64(nil), m.snapshot.NotificationsDisabled...)
}

func (m *Manager) SyncOnce(ctx context.Context) {
	pol, err := m.fetcher.GetPilotBotPolicy(ctx)
	if err != nil {
		log.Printf("pilot policy: class=pilot_policy_fetch_failed")
		return
	}

	// Explicit revokes apply even when bot_link_allowlist is empty (last dashboard participant removed).
	unlinked := m.applyRevocations(ctx, pol.RevokedPatients)
	if unlinked > 0 {
		log.Printf("pilot policy: revoked unlinked=%d", unlinked)
	}

	// Empty bot_link_allowlist is a valid snapshot (last dashboard participant removed).
	// Links are never mass-purged; only revoked_patients (applied above) may unlink.
	m.mu.Lock()
	copyPol := pol
	m.snapshot = &copyPol
	linkSet := m.effectiveLinkLocked()
	on := m.OnLinkAllow
	m.mu.Unlock()

	m.publishedLink.Store(linkSet)
	if on != nil {
		on(linkSet)
	}
}

// Ready reports whether a valid policy snapshot has been published at least once.
func (m *Manager) Ready() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snapshot != nil
}

func (m *Manager) effectiveLinkLocked() linkallow.Set {
	if m.linkAll {
		return linkallow.Everyone()
	}
	var fromPolicy []int64
	if m.snapshot != nil {
		fromPolicy = m.snapshot.BotLinkAllowlist
	}
	return linkallow.New(linkallow.UnionIDs(m.envLink, fromPolicy))
}

func (m *Manager) applyRevocations(ctx context.Context, revoked []gateway.RevokedPatient) int64 {
	if len(revoked) == 0 {
		return 0
	}
	_ = ctx
	var n int64
	for _, rev := range revoked {
		if rev.PatientID <= 0 || rev.RevokedAt == "" {
			continue
		}
		revokedAt, err := time.Parse(time.RFC3339Nano, rev.RevokedAt)
		if err != nil {
			revokedAt, err = time.Parse(time.RFC3339, rev.RevokedAt)
		}
		if err != nil {
			// Never log parse err / raw revoked_at (may contain phone/code).
			log.Printf("pilot policy: class=pilot_policy_parse_failed patient_id=%d", rev.PatientID)
			continue
		}
		removed, err := m.store.UnlinkRevokedBefore(rev.PatientID, revokedAt)
		if err != nil {
			log.Printf("pilot policy: class=pilot_policy_unlink_failed patient_id=%d", rev.PatientID)
			continue
		}
		n += removed
	}
	return n
}

// AudienceForReminders returns linked ∩ effective link ∩ effective reminder minus notifications_disabled.
// Before the first valid snapshot, returns nil so notifications cannot bypass notifications_disabled.
func (m *Manager) AudienceForReminders(linked []int64) []int64 {
	m.mu.RLock()
	if m.snapshot == nil {
		m.mu.RUnlock()
		return nil
	}
	linkSet := m.effectiveLinkLocked()
	var fromPolicy []int64
	if m.snapshot != nil {
		fromPolicy = m.snapshot.ReminderAllowlist
	}
	skip := m.snapshotNotificationsDisabledLocked()
	m.mu.RUnlock()

	linkAllow := linkSet.IDs()
	if linkSet.All() {
		linkAllow = linked
	}
	reminderAllow := linkallow.UnionIDs(m.envReminder, fromPolicy)
	targets := intersectPatientIDs(intersectPatientIDs(linked, linkAllow), reminderAllow)
	return filterOutIDs(targets, skip)
}

// AudienceForBookings is the same intersection as reminders.
func (m *Manager) AudienceForBookings(linked []int64) []int64 {
	return m.AudienceForReminders(linked)
}

func intersectPatientIDs(ids, allow []int64) []int64 {
	if len(ids) == 0 || len(allow) == 0 {
		return nil
	}
	set := make(map[int64]struct{}, len(allow))
	for _, id := range allow {
		set[id] = struct{}{}
	}
	var out []int64
	for _, id := range ids {
		if _, ok := set[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (m *Manager) snapshotNotificationsDisabledLocked() []int64 {
	if m.snapshot == nil {
		return nil
	}
	return m.snapshot.NotificationsDisabled
}

func filterOutIDs(ids, skip []int64) []int64 {
	if len(ids) == 0 || len(skip) == 0 {
		return ids
	}
	blocked := make(map[int64]struct{}, len(skip))
	for _, id := range skip {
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

// Start polls api-gateway until ctx is done.
func Start(ctx context.Context, interval time.Duration, m *Manager) {
	if interval <= 0 {
		interval = 60 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	m.SyncOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.SyncOnce(ctx)
		}
	}
}
