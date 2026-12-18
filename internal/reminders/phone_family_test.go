package reminders

import (
	"context"
	"errors"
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

type failPhoneSearch struct{}

func (failPhoneSearch) SearchByPhone(context.Context, string) ([]gateway.Patient, error) {
	return nil, errors.New("down")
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
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {
			{PatientID: 100, BirthDate: "1990-01-01"},
			{PatientID: 101, BirthDate: "2015-01-01"},
			{PatientID: 102, BirthDate: "1985-05-05"},
			{PatientID: 103, BirthDate: "1988-01-01"},
		},
	}}
	users, err := RecipientsForPatientNotice(context.Background(), search, st, 101, "79990000000", true)
	if err != nil {
		t.Fatalf("check=4 recip_class=%t", err != nil)
	}
	if len(users) != 2 {
		t.Fatalf("check=5 minor_phone_family n=%d", len(users))
	}
	// Orphan adult on phone → phone family may receive.
	users, err = RecipientsForPatientNotice(context.Background(), search, st, 103, "79990000000", false)
	if err != nil {
		t.Fatalf("check=6 orphan_recip_class=%t", err != nil)
	}
	if len(users) != 2 {
		t.Fatalf("check=7 orphan_phone_family n=%d", len(users))
	}
	// Adult claimed by independent MAX user → mutual-forbid for the other phone user.
	users, err = RecipientsForPatientNotice(context.Background(), search, st, 102, "79990000000", false)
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

func TestCanReceivePatientNotice_DirectFalseWhenCardLeavesPhone(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	left := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {{PatientID: 101, BirthDate: "2015-01-01"}},
	}}
	ok, err := CanReceivePatientNotice(context.Background(), left, st, 7, 100, "79990000000", false, nil)
	if err != nil || ok {
		t.Fatalf("check=3 direct_revoked ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = CanReceivePatientNotice(context.Background(), left, st, 7, 101, "79990000000", true, nil)
	if err != nil || ok {
		t.Fatalf("check=4 family_source_left ok=%t err_class=%t", ok, err != nil)
	}
	missing := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {{PatientID: 100, BirthDate: "1990-01-01"}},
	}}
	ok, err = CanReceivePatientNotice(context.Background(), missing, st, 7, 101, "79990000000", true, nil)
	if err != nil || ok {
		t.Fatalf("check=5 family_revoked ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = CanReceivePatientNotice(context.Background(), failPhoneSearch{}, st, 7, 100, "79990000000", false, nil)
	if ok || err == nil {
		t.Fatalf("check=6 search_fail_closed ok=%t err_class=%t", ok, err != nil)
	}
	users, err := RecipientsForPatientNotice(context.Background(), left, st, 100, "79990000000", false)
	if err != nil || len(users) != 0 {
		n := 0
		if users != nil {
			n = len(users)
		}
		t.Fatalf("check=7 direct_recipients n=%d err_class=%t", n, err != nil)
	}
}

func TestExpandAudienceByPhone_DropsCardMissingFromSearch(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {{PatientID: 101, BirthDate: "2015-01-01"}},
	}}
	got, err := ExpandAudienceByPhone(context.Background(), search, st, []int64{100}, now)
	if err != nil {
		t.Fatalf("check=3 expand_class=%t", err != nil)
	}
	seen := map[int64]bool{}
	for _, id := range got {
		seen[id] = true
	}
	if len(got) != 0 || seen[100] || seen[101] {
		t.Fatalf("check=4 no_expand_without_source n=%d", len(got))
	}
}

func TestRecipientsForPatientNotice_AlternatePhoneField(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000011", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	if err := st.LinkVerified(8, 200, "79990000022", "Other", now); err != nil {
		t.Fatalf("check=3 link_class=%t", err != nil)
	}
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000011": {{PatientID: 100, BirthDate: "1990-01-01"}},
		"79990000022": {
			{PatientID: 200, BirthDate: "1988-01-01"},
			{PatientID: 101, BirthDate: "2015-01-01"},
		},
	}}
	users, err := RecipientsForPatientNotice(context.Background(), search, st, 101, "79990000022", true)
	if err != nil {
		t.Fatalf("check=4 recip_class=%t", err != nil)
	}
	if len(users) != 1 || users[0].UserID != 8 {
		t.Fatalf("check=5 alt_phone n=%d", len(users))
	}
	ok, err := CanReceivePatientNotice(context.Background(), search, st, 8, 101, "79990000022", true, nil)
	if err != nil || !ok {
		t.Fatalf("check=6 alt_can_receive ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = CanReceivePatientNotice(context.Background(), search, st, 7, 101, "79990000022", true, nil)
	if err != nil || ok {
		t.Fatalf("check=7 other_link_phone ok=%t err_class=%t", ok, err != nil)
	}
}

func TestCanReceivePatientNotice_FamilyFalseWhenSourceLeavesPhone(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	// Target remains listed; the verified source card does not.
	left := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {{PatientID: 101, BirthDate: "2015-01-01"}},
	}}
	ok, err := CanReceivePatientNotice(context.Background(), left, st, 7, 101, "79990000000", true, nil)
	if err != nil || ok {
		t.Fatalf("check=3 family_source_left ok=%t err_class=%t", ok, err != nil)
	}
	users, err := RecipientsForPatientNotice(context.Background(), left, st, 101, "79990000000", true)
	if err != nil || len(users) != 0 {
		n := 0
		if users != nil {
			n = len(users)
		}
		t.Fatalf("check=4 family_recipients n=%d err_class=%t", n, err != nil)
	}
	both := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {
			{PatientID: 100, BirthDate: "1990-01-01"},
			{PatientID: 101, BirthDate: "2015-01-01"},
		},
	}}
	ok, err = CanReceivePatientNotice(context.Background(), both, st, 7, 101, "79990000000", true, nil)
	if err != nil || !ok {
		t.Fatalf("check=5 family_same_set ok=%t err_class=%t", ok, err != nil)
	}
}

func TestCanReceivePatientNotice_DisabledBlocksFamily(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {
			{PatientID: 100, BirthDate: "1990-01-01"},
			{PatientID: 101, BirthDate: "2015-01-01"},
		},
	}}
	ok, err := CanReceivePatientNotice(context.Background(), search, st, 7, 101, "79990000000", true, []int64{101})
	if err != nil || ok {
		t.Fatalf("check=3 family_disabled ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = CanReceivePatientNotice(context.Background(), search, st, 7, 100, "79990000000", false, []int64{100})
	if err != nil || ok {
		t.Fatalf("check=4 direct_disabled ok=%t err_class=%t", ok, err != nil)
	}
	ok, err = CanReceivePatientNotice(context.Background(), search, st, 7, 101, "79990000000", true, nil)
	if err != nil || !ok {
		t.Fatalf("check=5 family_allowed ok=%t err_class=%t", ok, err != nil)
	}
}

func TestExpandAudienceByPhone_SearchError(t *testing.T) {
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := st.LinkVerified(7, 100, "79990000000", "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	got, err := ExpandAudienceByPhone(context.Background(), failPhoneSearch{}, st, []int64{100}, now)
	if err == nil || len(got) != 0 {
		t.Fatalf("check=3 search_error n=%d err_class=%t", len(got), err != nil)
	}
}

func TestLookupConfirmedMinor_SearchErrorAndResults(t *testing.T) {
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	_, err := LookupConfirmedMinor(context.Background(), failPhoneSearch{}, "79990000000", 101, now)
	if err == nil {
		t.Fatal("check=1 search_error")
	}
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		"79990000000": {
			{PatientID: 100, BirthDate: "1990-01-01"},
			{PatientID: 101, BirthDate: "2015-01-01"},
		},
	}}
	minor, err := LookupConfirmedMinor(context.Background(), search, "79990000000", 999, now)
	if err != nil || minor {
		t.Fatalf("check=2 missing minor=%t err_class=%t", minor, err != nil)
	}
	minor, err = LookupConfirmedMinor(context.Background(), search, "79990000000", 100, now)
	if err != nil || minor {
		t.Fatalf("check=3 adult minor=%t err_class=%t", minor, err != nil)
	}
	minor, err = LookupConfirmedMinor(context.Background(), search, "79990000000", 101, now)
	if err != nil || !minor {
		t.Fatalf("check=4 child minor=%t err_class=%t", minor, err != nil)
	}
}

func TestSecondaryContactPhones_ParentOnExtraAndSiblingExpand(t *testing.T) {
	const phoneA = "79990000011"
	const phoneB = "79990000022"
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	if err := st.LinkVerified(7, 100, phoneB, "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	child := gateway.Patient{PatientID: 101, BirthDate: "2015-01-01", Phones: []string{phoneA, phoneB}}
	parent := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01", Phones: []string{phoneA, phoneB}}
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		phoneA: {child},
		phoneB: {parent, child},
	}}
	users, err := RecipientsForPatientNotice(context.Background(), search, st, 101, phoneA, true)
	if err != nil {
		t.Fatalf("check=3 recip_class=%t", err != nil)
	}
	if len(users) != 1 || users[0].UserID != 7 {
		t.Fatalf("check=4 parent_on_secondary n=%d", len(users))
	}
	ok, err := CanReceivePatientNotice(context.Background(), search, st, 7, 101, phoneA, true, nil)
	if err != nil || !ok {
		t.Fatalf("check=5 parent_can_receive ok=%t err_class=%t", ok, err != nil)
	}

	expandStore, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=6 storage_class=%t", err != nil)
	}
	defer expandStore.Close()
	if err := expandStore.LinkVerified(7, 100, phoneA, "Adult", now); err != nil {
		t.Fatalf("check=7 link_class=%t", err != nil)
	}
	source := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01", Phones: []string{phoneA, phoneB}}
	sibling := gateway.Patient{PatientID: 102, BirthDate: "2016-02-02", Phones: []string{phoneB}}
	expandSearch := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		phoneA: {source},
		phoneB: {source, sibling},
	}}
	got, err := ExpandAudienceByPhone(context.Background(), expandSearch, expandStore, []int64{100}, now)
	if err != nil {
		t.Fatalf("check=8 expand_class=%t", err != nil)
	}
	seen := map[int64]bool{}
	for _, id := range got {
		seen[id] = true
	}
	if !seen[100] || !seen[102] || len(got) != 2 {
		t.Fatalf("check=9 sibling_via_secondary n=%d", len(got))
	}
}

func TestCanReceivePatientNotice_MultipleSharedContactsConfirmedLast(t *testing.T) {
	const phoneA = "79990000031"
	const phoneB = "79990000032"
	const phoneC = "79990000033"
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	// User confirmed on the last shared contact only.
	if err := st.LinkVerified(7, 100, phoneC, "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	child := gateway.Patient{PatientID: 101, BirthDate: "2015-01-01", Phones: []string{phoneA, phoneB, phoneC}}
	parent := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01", Phones: []string{phoneA, phoneB, phoneC}}
	// Appointment phone is first; searches for A/B omit the confirmed parent link phone.
	search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		phoneA: {child, parent},
		phoneB: {child, parent},
		phoneC: {child, parent},
	}}
	ok, err := CanReceivePatientNotice(context.Background(), search, st, 7, 101, phoneA, true, nil)
	if err != nil || !ok {
		t.Fatalf("check=3 three_shared_last ok=%t err_class=%t", ok, err != nil)
	}

	// Two shared contacts: confirmed on second; appointment lists first first.
	st2, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=4 storage_class=%t", err != nil)
	}
	defer st2.Close()
	if err := st2.LinkVerified(8, 100, phoneB, "Adult", now); err != nil {
		t.Fatalf("check=5 link_class=%t", err != nil)
	}
	child2 := gateway.Patient{PatientID: 101, BirthDate: "2015-01-01", Phones: []string{phoneA, phoneB}}
	parent2 := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01", Phones: []string{phoneA, phoneB}}
	search2 := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
		phoneA: {child2, parent2},
		phoneB: {child2, parent2},
	}}
	ok, err = CanReceivePatientNotice(context.Background(), search2, st2, 8, 101, phoneA, true, nil)
	if err != nil || !ok {
		t.Fatalf("check=6 two_shared_second ok=%t err_class=%t", ok, err != nil)
	}
}

func TestCanReceivePatientNotice_SharedContactOrderPermutationOnce(t *testing.T) {
	const phoneA = "79990000041"
	const phoneB = "79990000042"
	const phoneC = "79990000043"
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	orders := [][]string{
		{phoneA, phoneB, phoneC},
		{phoneC, phoneA, phoneB},
		{phoneB, phoneC, phoneA},
	}
	for i, order := range orders {
		st, err := storage.New(":memory:")
		if err != nil {
			t.Fatalf("check=%d storage_class=%t", i*10+1, err != nil)
		}
		if err := st.LinkVerified(7, 100, phoneB, "Adult", now); err != nil {
			st.Close()
			t.Fatalf("check=%d link_class=%t", i*10+2, err != nil)
		}
		child := gateway.Patient{PatientID: 101, BirthDate: "2015-01-01", Phones: order}
		parent := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01", Phones: order}
		search := &fakePhoneSearch{byPhone: map[string][]gateway.Patient{
			phoneA: {child, parent},
			phoneB: {child, parent},
			phoneC: {child, parent},
		}}
		ok, err := CanReceivePatientNotice(context.Background(), search, st, 7, 101, order[0], true, nil)
		if err != nil || !ok {
			st.Close()
			t.Fatalf("check=%d perm_ok=%t err_class=%t", i*10+3, ok, err != nil)
		}
		users, err := RecipientsForPatientNotice(context.Background(), search, st, 101, order[0], true)
		st.Close()
		if err != nil {
			t.Fatalf("check=%d recip_err_class=%t", i*10+4, err != nil)
		}
		if len(users) != 1 || users[0].UserID != 7 {
			t.Fatalf("check=%d deliver_once n=%d", i*10+5, len(users))
		}
	}
}

func TestCanReceivePatientNotice_SharedContactSearchErrorTemporary(t *testing.T) {
	const phoneA = "79990000051"
	const phoneB = "79990000052"
	now := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	st, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("check=1 storage_class=%t", err != nil)
	}
	defer st.Close()
	if err := st.LinkVerified(7, 100, phoneB, "Adult", now); err != nil {
		t.Fatalf("check=2 link_class=%t", err != nil)
	}
	child := gateway.Patient{PatientID: 101, BirthDate: "2015-01-01", Phones: []string{phoneA, phoneB}}
	parent := gateway.Patient{PatientID: 100, BirthDate: "1990-01-01", Phones: []string{phoneA, phoneB}}
	search := &seqFailPhoneSearch{
		ok: map[string][]gateway.Patient{
			phoneA: {child, parent},
		},
		failPhone: phoneB,
	}
	ok, err := CanReceivePatientNotice(context.Background(), search, st, 7, 101, phoneA, true, nil)
	if err == nil || ok {
		t.Fatalf("check=3 temp_error ok=%t err_class=%t", ok, err != nil)
	}
}

type seqFailPhoneSearch struct {
	ok        map[string][]gateway.Patient
	failPhone string
}

func (s *seqFailPhoneSearch) SearchByPhone(_ context.Context, phone string) ([]gateway.Patient, error) {
	if phone == s.failPhone {
		return nil, errors.New("down")
	}
	if s.ok == nil {
		return nil, nil
	}
	return s.ok[phone], nil
}

func TestFilterDisabledPatients_Priority(t *testing.T) {
	got := FilterDisabledPatients([]int64{100, 101, 102}, []int64{101})
	if len(got) != 2 || PatientNotificationsDisabled(101, []int64{101}) != true {
		t.Fatalf("check=1 n=%d", len(got))
	}
}

func TestPreferConfirmedContact_OrdersBindingFirst(t *testing.T) {
	got := preferConfirmedContact([]string{"a", "b", "c"}, "b")
	if len(got) != 3 || got[0] != "b" || got[1] != "a" || got[2] != "c" {
		t.Fatalf("check=1 n=%d", len(got))
	}
}
