package policy

import (
	"context"
	"log"
	"sync"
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

	purgeAfterFirst bool
	OnLinkAllow     func(linkallow.Set)
}

func NewManager(fetcher Fetcher, store *storage.Storage, envLink, envReminder []int64, linkAll bool) *Manager {
	return &Manager{
		fetcher:     fetcher,
		store:       store,
		envLink:     envLink,
		envReminder: envReminder,
		linkAll:     linkAll,
	}
}

func (m *Manager) LinkAllowSet() linkallow.Set {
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
		log.Printf("pilot policy: fetch: %v", err)
		return
	}
	if !acceptSnapshot(pol, m.baselineNonEmpty()) {
		log.Printf("pilot policy: rejected update (empty bot_link_allowlist)")
		return
	}

	m.mu.Lock()
	copyPol := pol
	m.snapshot = &copyPol
	linkSet := m.effectiveLinkLocked()
	m.mu.Unlock()

	unlinked := m.applyRevocations(ctx, pol.RevokedPatients)
	if unlinked > 0 {
		log.Printf("pilot policy: revoked unlinked %d user(s)", unlinked)
	}

	m.mu.Lock()
	if !m.purgeAfterFirst {
		if !linkSet.Empty() && !linkSet.All() {
			n, err := m.store.PurgeLinksOutsideAllowlist(linkSet)
			if err != nil {
				log.Printf("pilot policy: purge outside allowlist: %v", err)
			} else if n > 0 {
				log.Printf("pilot policy: purge outside allowlist: removed %d", n)
			}
		}
		m.purgeAfterFirst = true
	}
	on := m.OnLinkAllow
	m.mu.Unlock()

	if on != nil {
		on(linkSet)
	}
}

func (m *Manager) baselineNonEmpty() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.linkAll {
		return true
	}
	if len(m.envLink) > 0 {
		return true
	}
	if m.snapshot != nil && len(m.snapshot.BotLinkAllowlist) > 0 {
		return true
	}
	return false
}

// acceptSnapshot reports whether bot_link_allowlist is safe to store as the sole policy source.
func acceptSnapshot(pol gateway.PilotBotPolicy, baselineNonEmpty bool) bool {
	if len(pol.BotLinkAllowlist) == 0 && baselineNonEmpty {
		return false
	}
	if len(pol.BotLinkAllowlist) == 0 {
		return false
	}
	return true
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
		revokedAt, err := time.Parse(time.RFC3339, rev.RevokedAt)
		if err != nil {
			log.Printf("pilot policy: patient_id=%d bad revoked_at: %v", rev.PatientID, err)
			continue
		}
		links, err := m.store.AllLinksByPatientID(rev.PatientID)
		if err != nil {
			log.Printf("pilot policy: patient_id=%d links: %v", rev.PatientID, err)
			continue
		}
		for _, link := range links {
			if !revokedAt.After(link.CreatedAt) {
				continue
			}
			if err := m.store.Unlink(link.UserID); err != nil {
				log.Printf("pilot policy: unlink user_id=%d patient_id=%d: %v", link.UserID, rev.PatientID, err)
				continue
			}
			n++
		}
	}
	return n
}

// AudienceForReminders returns linked ∩ effective link ∩ effective reminder minus notifications_disabled.
func (m *Manager) AudienceForReminders(linked []int64) []int64 {
	m.mu.RLock()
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