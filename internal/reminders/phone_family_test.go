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

func TestExpandAudienceByPhone_IncludesFamilyCards(t *testing.T) {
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
			{PatientID: 100, FullName: "Adult"},
			{PatientID: 101, FullName: "Child"},
		},
	}}
	got, err := ExpandAudienceByPhone(context.Background(), search, st, []int64{100})
	if err != nil {
		t.Fatalf("check=3 expand_class=%t", err != nil)
	}
	if len(got) != 2 {
		t.Fatalf("check=4 n=%d", len(got))
	}
	seen := map[int64]bool{}
	for _, id := range got {
		seen[id] = true
	}
	if !seen[100] || !seen[101] {
		t.Fatalf("check=5 family_incomplete")
	}
}

func TestRecipientsForPatientNotice_PhoneFamily(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	users, err := RecipientsForPatientNotice(st, 101, "79990000000")
	if err != nil {
		t.Fatalf("check=3 recip_class=%t", err != nil)
	}
	if len(users) != 1 || users[0].UserID != 7 {
		t.Fatalf("check=4 n=%d", len(users))
	}
	ok, err := st.CanReceivePatientNotice(7, 101, "79990000000")
	if err != nil || !ok {
		t.Fatalf("check=5 can_receive ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = st.CanReceivePatientNotice(7, 101, "79991111111")
	if err != nil || ok {
		t.Fatalf("check=6 other_phone ok=%t err_class=%t", ok, err != nil)
	}
}
