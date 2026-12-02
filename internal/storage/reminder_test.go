package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestReminderLog_PerUserIdempotent(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	const motID int64 = 12345
	const kind = "d1"

	sent, err := s.WasReminderSent(motID, kind, 10)
	if err != nil || sent {
		t.Fatalf("initial sent=%v err=%v", sent, err)
	}

	if err := s.MarkReminderSent(motID, kind, 10); err != nil {
		t.Fatalf("MarkReminderSent: %v", err)
	}
	sent, err = s.WasReminderSent(motID, kind, 10)
	if err != nil || !sent {
		t.Fatalf("after mark A: sent=%v err=%v", sent, err)
	}
	sent, err = s.WasReminderSent(motID, kind, 20)
	if err != nil || sent {
		t.Fatalf("B must still be pending: sent=%v err=%v", sent, err)
	}

	if err := s.MarkReminderSent(motID, kind, 10); err != nil {
		t.Fatalf("duplicate mark: %v", err)
	}
}

func TestReminderLog_LegacyGlobalMarkBlocksAllUsers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE reminder_log (
  planning_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  sent_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (planning_id, kind)
);
INSERT INTO reminder_log (planning_id, kind) VALUES (9, 'd1');
`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, uid := range []int64{1, 2} {
		sent, err := s.WasReminderSent(9, "d1", uid)
		if err != nil || !sent {
			t.Fatalf("legacy mark must block user %d: sent=%v err=%v", uid, sent, err)
		}
	}
}

func TestUsersByPatientID(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	if err := s.LinkVerified(100, 5001, "79991111111", "Анна", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkVerified(101, 5001, "79992222222", "Мама Анны", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.Link(102, 5001, "79993333333", "Старая"); err != nil {
		t.Fatal(err)
	}

	users, err := s.UsersByPatientID(5001)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 {
		t.Fatalf("want 2 users, got %d", len(users))
	}

	if u, err := s.UsersByPatientID(0); err != nil || len(u) != 0 {
		t.Fatalf("patient_id=0: %v %d", err, len(u))
	}

	ok, err := s.IsLinked(101, 5001)
	if err != nil || !ok {
		t.Fatalf("IsLinked 101: %v %v", ok, err)
	}
	ok, err = s.IsLinked(101, 9)
	if err != nil || ok {
		t.Fatalf("IsLinked wrong patient: %v %v", ok, err)
	}
}
