package displayname

import "testing"

func TestGreetingName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Иванов Иван Иванович", "Иван Иванович"},
		{"Иванов Иван", "Иван"},
		{"Иван", "Иван"},
		{"  Иванов   Иван   Иванович  ", "Иван Иванович"},
		{"Иванов Иван Иванович Мл.", "Иван Иванович"},
		{"Петров Пётр Петрович", "Пётр Петрович"},
		{"", ""},
		// third token already ends the given name — do not duplicate
		{"Смирнов Иван Иванович Иванович", "Иван Иванович"},
		// given already ends with patronymic token (ё/е)
		{"Орлов Иван Иванович", "Иван Иванович"},
	}
	for _, tc := range cases {
		if got := GreetingName(tc.in); got != tc.want {
			t.Fatalf("GreetingName(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
	// PRENOM is already "Иван Иванович" when PATRONYME repeats as fourth field — covered above.
	if got := GreetingName("Смирнов Иван Иванович"); got != "Иван Иванович" {
		t.Fatalf("got %q", got)
	}
}

func TestGreetingName_GivenAlreadyHasPatronym(t *testing.T) {
	// Two-field middle: surname + "Иван Иванович" as one token is impossible via Fields;
	// simulate via three tokens where given ends with patronymic words already joined would need
	// "Иванов" "Иван Иванович" — Fields splits that. Exercise endsWithPatronym via:
	if got := GreetingName("Иванов Иван Иванович"); got != "Иван Иванович" {
		t.Fatalf("got %q", got)
	}
	// When given == patronymic (single token equals), still return it once.
	if got := GreetingName("Иванов Иванович Иванович"); got != "Иванович" {
		t.Fatalf("got %q", got)
	}
}

func TestProfileLabel(t *testing.T) {
	cases := []struct {
		full, birth, want string
	}{
		{"Щебетова Елена Владимировна", "1986-03-15", "Щебетова Елена Владимировна, 1986"},
		{"Иванов Иван", "1990-01-02", "Иванов Иван, 1990"},
		{"Иванов Иван Иванович", "", "Иванов Иван Иванович"},
		{"", "1986-01-01", "1986"},
		{"  ", "abcd", ""},
		{"Мартынов Дмитрий", "1980-05-02", "Мартынов Дмитрий, 1980"},
	}
	for _, tc := range cases {
		if got := ProfileLabel(tc.full, tc.birth); got != tc.want {
			t.Fatalf("ProfileLabel(%q,%q)=%q want %q", tc.full, tc.birth, got, tc.want)
		}
	}
}
