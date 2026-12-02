package servicefilter

import "testing"

func TestNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Проверка карты", "проверка карты"},
		{"  ПРОВЕРКА   КАРТЫ  ", "проверка карты"},
		{"Заявка в КЦ", "заявка в кц"},
		{"заявка-в-кц", "заявка в кц"},
		{"Заявка в К.Ц.", "заявка в кц"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Fatalf("Normalize(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestExcluded_Defaults(t *testing.T) {
	f := Default()
	for _, s := range []string{"Проверка карты", "проверка  карты", "Заявка в КЦ", "ЗАЯВКА В КЦ"} {
		if !f.Excluded(s, "") {
			t.Fatalf("must exclude %q", s)
		}
	}
	if f.Excluded("Терапия", "") || f.Excluded("Прием терапевта", "") {
		t.Fatal("must keep regular services")
	}
}

func TestExcluded_CodesFromEnv(t *testing.T) {
	f := New(nil, []string{"1042", "KC-1"})
	if !f.Excluded("", "1042") || !f.Excluded("1042", "") {
		t.Fatal("code exclusion")
	}
	if !f.Excluded("KC-1", "") {
		t.Fatal("token code")
	}
	if f.Excluded("Терапия", "999") {
		t.Fatal("unrelated")
	}
}

func TestNew_ExplicitEmptyNamesDisablesDefaults(t *testing.T) {
	f := New([]string{}, nil)
	if f.Excluded("Проверка карты", "") {
		t.Fatal("empty names must disable defaults")
	}
}

func TestNew_NilNamesKeepsBuiltIns(t *testing.T) {
	f := New(nil, nil)
	if !f.Excluded("Проверка карты", "") || !f.Excluded("Заявка в КЦ", "") {
		t.Fatal("nil names must keep built-ins")
	}
}
