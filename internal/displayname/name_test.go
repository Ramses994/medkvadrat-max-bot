package displayname

import (
	"strings"
	"testing"
)

func TestGreetingName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Иванов Иван Иванович", "Иван Иванович"},
		{"Иван Иванович", "Иван Иванович"},
		{"Ван Дамм Иван Иванович", "Иван Иванович"},
		{"Иван Иванович Иванов", "Иван Иванович"},
		{"Иванов Иван", "Иван"},
		{"Иван", "Иван"},
		{"  Иванов   Иван   Иванович  ", "Иван Иванович"},
		{"Петров Пётр Петрович", "Пётр Петрович"},
		{"Сидорова Анна Ивановна", "Анна Ивановна"},
		{"", ""},
		// no clear patronymic among 3+ tokens → neutral
		{"А Б В", ""},
		{"Смирнов А Б В", ""},
		// surname ending in -евич looks like patronymic → multiple pairs → neutral
		{"Де Гуревич Иван Иванович", ""},
		{"Ван Гуревич Пётр Петрович", ""},
		// single false-positive-looking surname without a second pair stays a pair
		{"Гуревич Иван Иванович", "Иван Иванович"},
		// second token is the only non-patronymic→patronymic pair (third is skipped)
		{"Иванов Иванович Иванович", "Иванов Иванович"},
	}
	for _, tc := range cases {
		if got := GreetingName(tc.in); got != tc.want {
			t.Fatalf("GreetingName(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestProfileLabel(t *testing.T) {
	cases := []struct {
		full, birth, want string
	}{
		{"Щебетова Елена Владимировна", "1986-03-15", "Щебетова Елена Владимировна, 1986"},
		{"Иванов Иван", "1990-01-02", "Иванов Иван, 1990"},
		{"Иванов Иван Иванович", "", "Иванов Иван Иванович"},
		{"", "1986-01-01", "Профиль, 1986"},
		{"  ", "abcd", "Профиль"},
		{"", "", "Профиль"},
		{"Мартынов Дмитрий", "1980-05-02", "Мартынов Дмитрий, 1980"},
		// must not treat DD.MM.YYYY as year
		{"Иванов Иван", "15.03.1986", "Иванов Иван"},
	}
	for _, tc := range cases {
		got := ProfileLabel(tc.full, tc.birth)
		if got != tc.want {
			t.Fatalf("ProfileLabel(%q,%q)=%q want %q", tc.full, tc.birth, got, tc.want)
		}
		if strings.Contains(got, "03-15") || strings.Contains(got, "15.03") {
			t.Fatalf("full birth date leaked: %q", got)
		}
	}
}

func TestProfileLabels_TwinsSameInitialsAndBirth(t *testing.T) {
	refs := []ProfileRef{
		{FullName: "Иванов Иван Иванович", BirthDate: "2010-01-01", PatientID: 101},
		{FullName: "Иванов Иван Иванович", BirthDate: "2010-01-01", PatientID: 102},
	}
	got := ProfileLabels(refs)
	if len(got) != 2 || got[0] == got[1] {
		t.Fatalf("twins must differ: %#v", got)
	}
	for i, label := range got {
		if !strings.Contains(label, "Иванов Иван Иванович, 2010") {
			t.Fatalf("label[%d]=%q", i, label)
		}
		if !strings.Contains(label, "карточка") {
			t.Fatalf("collision must add card id: %q", label)
		}
		if strings.Contains(label, "01-01") || strings.Contains(label, "01.01") {
			t.Fatalf("full birth date leaked: %q", label)
		}
	}
	if !strings.Contains(got[0], "101") || !strings.Contains(got[1], "102") {
		t.Fatalf("ids missing: %#v", got)
	}
}
