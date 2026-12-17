package storage

import (
	"testing"
	"time"
)

func TestVerifiedByPhone(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer s.Close()

	if link, err := s.VerifiedByPhone("79990000000", []int64{10}); err != nil || link != nil {
		t.Fatalf("check=2 empty err_class=%t present=%t", err != nil, link != nil)
	}

	if err := s.Link(1, 10, "79990000000", "Draft"); err != nil {
		t.Fatalf("check=3 link_class=%t", err != nil)
	}
	if link, err := s.VerifiedByPhone("79990000000", []int64{10}); err != nil || link != nil {
		t.Fatalf("check=4 unverified err_class=%t present=%t", err != nil, link != nil)
	}

	same := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := s.LinkVerified(2, 20, "79990000000", "OtherCard", same); err != nil {
		t.Fatalf("check=5 link_class=%t", err != nil)
	}
	if err := s.LinkVerified(3, 10, "79990000000", "AllowedLow", same); err != nil {
		t.Fatalf("check=6 link_class=%t", err != nil)
	}
	if err := s.LinkVerified(5, 10, "79990000000", "AllowedHigh", same); err != nil {
		t.Fatalf("check=7 link_class=%t", err != nil)
	}

	// Patient 20 linked but not in allowlist → ignored; among patient 10 pick user_id DESC (5).
	link, err := s.VerifiedByPhone("79990000000", []int64{10})
	if err != nil || link == nil || link.UserID != 5 || link.PatientID != 10 {
		uid, pid := int64(0), int64(0)
		if link != nil {
			uid, pid = link.UserID, link.PatientID
		}
		t.Fatalf("check=8 err_class=%t user=%d patient=%d", err != nil, uid, pid)
	}

	// Allowlist only patient 20 → that link.
	link, err = s.VerifiedByPhone("79990000000", []int64{20})
	if err != nil || link == nil || link.UserID != 2 || link.PatientID != 20 {
		uid, pid := int64(0), int64(0)
		if link != nil {
			uid, pid = link.UserID, link.PatientID
		}
		t.Fatalf("check=9 err_class=%t user=%d patient=%d", err != nil, uid, pid)
	}

	// Allowlist does not match any verified patient.
	link, err = s.VerifiedByPhone("79990000000", []int64{99})
	if err != nil || link != nil {
		t.Fatalf("check=10 err_class=%t present=%t", err != nil, link != nil)
	}

	all, err := s.VerifiedLinksByPhone("79990000000", []int64{10, 20})
	if err != nil || len(all) != 3 {
		t.Fatalf("check=11 links_n=%d err_class=%t", len(all), err != nil)
	}
	if all[0].UserID != 5 || all[0].PatientID != 10 {
		t.Fatalf("check=12 newest_user=%d newest_patient=%d", all[0].UserID, all[0].PatientID)
	}
	pids := map[int64]int{}
	for _, row := range all {
		pids[row.PatientID]++
	}
	if pids[10] != 2 || pids[20] != 1 {
		t.Fatalf("check=13 pid10=%d pid20=%d", pids[10], pids[20])
	}
}
