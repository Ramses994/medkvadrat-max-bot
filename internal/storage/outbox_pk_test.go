package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNoticeOutbox_CompositePKAllowsSamePlanningDifferentUsers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot.db")
	st, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 6, 23, 12, 0, 0, 0, time.UTC)
	one := 1
	if err := st.EnqueueNoticesAndCursor([]OutboxItem{
		{PlanningID: 1, PatientID: 100, UserID: 7, Service: "Прием", MessengerNotify: &one, DateConsultation: "2026-06-26 19:30"},
		{PlanningID: 1, PatientID: 100, UserID: 8, Service: "Прием", MessengerNotify: &one, DateConsultation: "2026-06-26 19:30"},
	}, `{"created_at":"x","planning_id":0}`, now); err != nil {
		t.Fatal(err)
	}
	items, err := st.DueOutbox(now, 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
}
