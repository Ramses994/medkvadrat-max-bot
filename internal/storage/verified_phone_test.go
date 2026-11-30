package storage

import (
	"testing"
	"time"
)

func TestVerifiedByPhone(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if link, err := s.VerifiedByPhone("79990000000"); err != nil || link != nil {
		t.Fatalf("empty: link=%v err=%v", link, err)
	}

	if err := s.Link(1, 10, "79990000000", "Draft"); err != nil {
		t.Fatal(err)
	}
	if link, err := s.VerifiedByPhone("79990000000"); err != nil || link != nil {
		t.Fatalf("unverified must be ignored: %+v err=%v", link, err)
	}

	older := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := s.LinkVerified(2, 20, "79990000000", "Old", older); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkVerified(3, 30, "79990000000", "New", newer); err != nil {
		t.Fatal(err)
	}
	link, err := s.VerifiedByPhone("79990000000")
	if err != nil || link == nil || link.UserID != 3 || link.PatientID != 30 {
		t.Fatalf("want newest verified user=3: %+v err=%v", link, err)
	}
}
