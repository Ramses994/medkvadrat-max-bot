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

	if link, err := s.VerifiedByPhone("79990000000", []int64{10}); err != nil || link != nil {
		t.Fatalf("empty: link=%v err=%v", link, err)
	}

	if err := s.Link(1, 10, "79990000000", "Draft"); err != nil {
		t.Fatal(err)
	}
	if link, err := s.VerifiedByPhone("79990000000", []int64{10}); err != nil || link != nil {
		t.Fatalf("unverified must be ignored: %+v err=%v", link, err)
	}

	same := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := s.LinkVerified(2, 20, "79990000000", "OtherCard", same); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkVerified(3, 10, "79990000000", "AllowedLow", same); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkVerified(5, 10, "79990000000", "AllowedHigh", same); err != nil {
		t.Fatal(err)
	}

	// Patient 20 linked but not in allowlist → ignored; among patient 10 pick user_id DESC (5).
	link, err := s.VerifiedByPhone("79990000000", []int64{10})
	if err != nil || link == nil || link.UserID != 5 || link.PatientID != 10 {
		t.Fatalf("want user=5 patient=10: %+v err=%v", link, err)
	}

	// Allowlist only patient 20 → that link.
	link, err = s.VerifiedByPhone("79990000000", []int64{20})
	if err != nil || link == nil || link.UserID != 2 || link.PatientID != 20 {
		t.Fatalf("want user=2 patient=20: %+v err=%v", link, err)
	}

	// Allowlist does not match any verified patient.
	link, err = s.VerifiedByPhone("79990000000", []int64{99})
	if err != nil || link != nil {
		t.Fatalf("want nil: %+v err=%v", link, err)
	}
}
