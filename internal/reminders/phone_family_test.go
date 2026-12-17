package reminders

import (
	"context"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

type fakePhoneSearch struct {
	byPhone map[string][]gateway.Patient
}

func (f *fakePhoneSearch) SearchByPhone(_ context.Context, phone string) ([]gateway.Patient, error) {
	if f == nil || f.byPhone == nil {
		return nil, nil
	}
	return f.byPhone[phone], nil
}

func TestIsConfirmedMinor_RejectsBadAndFuture(t *testing.T) {
	today := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		birth string
		want  bool
	}{
		{name: "empty", birth: "", want: false},
		{name: "garbage", birth: "not-a-date", want: false},
		{name: "partial", birth: "2010-13", want: false},
		{name: "trailing", birth: "2015-01-01X", want: false},
		{name: "trailing_space_time", birth: "2015-01-01T00:00:00", want: false},
		{name: "future", birth: "2025-01-01", want: false},
		{name: "today", birth: "2024-06-15", want: true},
		{name: "age17", birth: "2006-06-16", want: true},
		{name: "age18exact", birth: "2006-06-15", want: false},
		{name: "age18plus", birth: "2000-01-01", want: false},
		{name: "child", birth: "2015-01-01", want: true},
	}
	for i, tc := range cases {
		if got := IsConfirmedMinor(tc.birth, today); got != tc.want {
			t.Fatalf("check=%d name=%s got=%t want=%t", i+1, tc.name, got, tc.want)
		}
	}
}

func TestExpandAudienceByPhone_IncludesPhoneFamily(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(1, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {
			{PatientID: 100, FullName: "Adult", BirthDate: "1990-01-01"},
			{PatientID: 101, FullName: "Child", BirthDate: "2015-01-01"},
			{PatientID: 102, FullName: "OtherAdult", BirthDate: "1985-05-05"},
		},
	}}
	got, err := ExpandAudienceByPhone(context.Background(), search, st, []int64{100}, now)
	if err != nil {
		t.Fatalf("check=3 expand_class=%t", err != nil)
	}
	seen := map[int64]bool{}
	for _, id := range got {
		seen[id] = true
	}
	if !seen[100] || !seen[101] || !seen[102] || len(got) != 3 {
		t.Fatalf("check=4 family_scope n=%d", len(got))
	}
}

func TestRecipientsForPatientNotice_PhoneFamilyAndMutualForbid(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	if err := st.LinkVerified(8, 102, "79990000000", "OtherAdult", now); err != nil {
		t.Fatalf("check=3 link_class=%t", err != nil)
	}
	users, err := RecipientsForPatientNotice(st, 101, "79990000000", true)
	if err != nil {
		t.Fatalf("check=4 recip_class=%t", err != nil)
	}
	if len(users) != 2 {
		t.Fatalf("check=5 minor_phone_family n=%d", len(users))
	}
	// Orphan adult on phone → phone family may receive.
	users, err = RecipientsForPatientNotice(st, 103, "79990000000", false)
	if err != nil {
		t.Fatalf("check=6 orphan_recip_class=%t", err != nil)
	}
	if len(users) != 2 {
		t.Fatalf("check=7 orphan_phone_family n=%d", len(users))
	}
	// Adult claimed by independent MAX user → mutual-forbid for the other phone user.
	users, err = RecipientsForPatientNotice(st, 102, "79990000000", false)
	if err != nil {
		t.Fatalf("check=8 claimed_recip_class=%t", err != nil)
	}
	if len(users) != 1 || users[0].UserID != 8 {
		t.Fatalf("check=9 mutual_forbid n=%d", len(users))
	}
	ok, err := st.CanReceivePatientNotice(7, 101, "79990000000", true)
	if err != nil || !ok {
		t.Fatalf("check=10 can_receive_minor ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = st.CanReceivePatientNotice(7, 102, "79990000000", false)
	if err != nil || ok {
		t.Fatalf("check=11 can_receive_claimed ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = st.CanReceivePatientNotice(7, 103, "79990000000", false)
	if err != nil || !ok {
		t.Fatalf("check=12 can_receive_orphan ok=%t err_class=%t", ok, err != nil)
	}
}

func TestFilterDisabledPatients_Priority(t *testing.T) {
	got := FilterDisabledPatients([]int64{100, 101, 102}, []int64{101})
	if len(got) != 2 || PatientNotificationsDisabled(101, []int64{101}) != true {
		t.Fatalf("check=1 n=%d", len(got))
	}
}
