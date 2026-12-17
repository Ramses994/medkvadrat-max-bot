package handlers

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/linkallow"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

type fakeMax struct {
	messages     []string
	answers      []string
	replaced     string
	notification string
	keyboards    []keyboardSend
}

type keyboardSend struct {
	recipient int64
	byUser    bool
	text      string
	rows      [][]maxclient.CallbackButton
}

func (f *fakeMax) SendMessage(_ context.Context, _ int64, text string) error {
	f.messages = append(f.messages, text)
	return nil
}

func (f *fakeMax) AnswerCallback(_ context.Context, _, text string) error {
	f.answers = append(f.answers, text)
	return nil
}

func (f *fakeMax) AnswerCallbackReplace(_ context.Context, _, notification, text string) error {
	f.notification = notification
	f.replaced = text
	return nil
}

func (f *fakeMax) SendMessageWithKeyboard(_ context.Context, recipient int64, byUser bool, text string, rows [][]maxclient.CallbackButton) error {
	f.messages = append(f.messages, text)
	f.keyboards = append(f.keyboards, keyboardSend{recipient: recipient, byUser: byUser, text: text, rows: rows})
	return nil
}

func (f *fakeMax) SendContactRequest(_ context.Context, _ int64, text, _ string) error {
	f.messages = append(f.messages, text)
	return nil
}

type fakeGW struct {
	patients    []gateway.Patient
	labCalls    int
	searchCalls int
	labPanels   []gateway.LabPanel
	searchErr   error
}

func (f *fakeGW) SearchByPhone(context.Context, string) ([]gateway.Patient, error) {
	f.searchCalls++
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	return f.patients, nil
}

func (f *fakeGW) GetLabPanels(context.Context, int, int) ([]gateway.LabPanel, error) {
	f.labCalls++
	return f.labPanels, nil
}

func (f *fakeGW) PostConfirmation(context.Context, int64, string, int64, string) (string, bool, bool, error) {
	return "confirmed", false, false, nil
}

type seqGW struct {
	lists [][]gateway.Patient
	n     int
}

func (s *seqGW) SearchByPhone(context.Context, string) ([]gateway.Patient, error) {
	i := s.n
	if i >= len(s.lists) {
		i = len(s.lists) - 1
	}
	s.n++
	return s.lists[i], nil
}

func (s *seqGW) GetLabPanels(context.Context, int, int) ([]gateway.LabPanel, error) {
	return nil, nil
}

func (s *seqGW) PostConfirmation(context.Context, int64, string, int64, string) (string, bool, bool, error) {
	return "", false, false, nil
}

func TestPatientSelection_UsesShownOrderWhenSearchReverses(t *testing.T) {
	shown := []gateway.Patient{{PatientID: 10, FullName: "Тест Тестовый", BirthDate: "1985-01-01"}, {PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}}
	gw := &seqGW{lists: [][]gateway.Patient{shown, {{PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}, {PatientID: 10, FullName: "Тест Тестовый", BirthDate: "1985-01-01"}}}}
	h, st := testHandler(t, []int64{10, 20}, &fakeGW{})
	h.gateway = gw
	fm := h.max.(*fakeMax)

	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	row1OK := strings.Contains(fm.messages[0], "1. Тест Тестовый, 1985")
	row2OK := strings.Contains(fm.messages[0], "2. Мартынов Дмитрий, 1980")
	if !row1OK || !row2OK {
		t.Fatalf("check=2 list_flags r1=%t r2=%t", row1OK, row2OK)
	}
	_, ids, _, _, ok, err := st.PendingChoice(42, time.Now())
	if err != nil || !ok || len(ids) != 2 || ids[0] != 10 || ids[1] != 20 {
		t.Fatalf("check=3 saved_n=%d ok=%t err_class=%s id0=%d id1=%d", len(ids), ok, handlerErrClass(err), safeID(ids, 0), safeID(ids, 1))
	}
	if err := h.handlePatientSelection(context.Background(), 1, 42, "79991112233", "1"); err != nil {
		t.Fatalf("check=4 class=%s", handlerErrClass(err))
	}
	if !strings.Contains(fm.messages[len(fm.messages)-1], "ДД.ММ.ГГГГ") {
		t.Fatal("check=5 birth_prompt_missing")
	}
	if err := h.handlePatientSelection(context.Background(), 1, 42, "79991112233", "01.01.1985"); err != nil {
		t.Fatalf("check=6 class=%s", handlerErrClass(err))
	}
	link, err := st.GetByUserID(42)
	linkedOK := err == nil && link != nil && link.PatientID == 10 && link.FullName == "Тест Тестовый"
	if !linkedOK {
		t.Fatalf("check=7 link_ok=%t err_class=%s pid=%d", linkedOK, handlerErrClass(err), linkPID(link))
	}
	confirmOK := strings.Contains(fm.messages[len(fm.messages)-1], "Тест Тестовый")
	confirmLeak := strings.Contains(fm.messages[len(fm.messages)-1], "Мартынов Дмитрий")
	if !confirmOK || confirmLeak {
		t.Fatalf("check=8 confirm_ok=%t leak=%t", confirmOK, confirmLeak)
	}
	if _, _, _, _, still, _ := st.PendingChoice(42, time.Now()); still {
		t.Fatal("check=9 pending_after_bind")
	}
}

func safeID(ids []int64, i int) int64 {
	if i < 0 || i >= len(ids) {
		return 0
	}
	return ids[i]
}

func linkPID(link *storage.UserLink) int64 {
	if link == nil {
		return 0
	}
	return link.PatientID
}

func TestPatientSelection_ExpiredRefuses(t *testing.T) {
	h, st := testHandler(t, []int64{10, 20}, &fakeGW{})
	h.gateway = &seqGW{lists: [][]gateway.Patient{{{PatientID: 10, FullName: "Тест Тестовый", BirthDate: "1985-01-01"}, {PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}}}}
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	if err := st.SavePendingChoice(42, "79991112233", []int64{10, 20}, time.Now().Add(-16*time.Minute)); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	fm := h.max.(*fakeMax)
	if err := h.handlePatientSelection(context.Background(), 1, 42, "79991112233", "1"); err != nil {
		t.Fatalf("check=3 class=%s", handlerErrClass(err))
	}
	if !strings.Contains(fm.messages[len(fm.messages)-1], "Список устарел") {
		t.Fatal("check=4 stale_prompt_missing")
	}
	link, _ := st.GetByUserID(42)
	if link != nil && link.PatientID != 0 {
		t.Fatalf("check=5 bound_pid=%d", link.PatientID)
	}
}

func TestPatientSelection_MissingIDRefuses(t *testing.T) {
	gw := &seqGW{lists: [][]gateway.Patient{
		{{PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}, {PatientID: 10, FullName: "Тест Тестовый", BirthDate: "1985-01-01"}},
		{{PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}},
	}}
	h, st := testHandler(t, []int64{10, 20}, &fakeGW{})
	h.gateway = gw
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	fm := h.max.(*fakeMax)
	if err := h.handlePatientSelection(context.Background(), 1, 42, "79991112233", "1"); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if err := h.handlePatientSelection(context.Background(), 1, 42, "79991112233", "01.01.1985"); err != nil {
		t.Fatalf("check=3 class=%s", handlerErrClass(err))
	}
	link, _ := st.GetByUserID(42)
	if link == nil || link.PatientID != 0 {
		t.Fatalf("check=4 unbound_fail pid=%d present=%t", linkPID(link), link != nil)
	}
	if strings.Contains(fm.messages[len(fm.messages)-1], "успешно") {
		t.Fatal("check=5 success_leak")
	}
}

func TestPatientSelection_OutOfRangeRefuses(t *testing.T) {
	h, st := testHandler(t, []int64{10, 20}, &fakeGW{})
	h.gateway = &seqGW{lists: [][]gateway.Patient{{{PatientID: 10, FullName: "Тест Тестовый", BirthDate: "1985-01-01"}, {PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}}}}
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	if err := h.handlePatientSelection(context.Background(), 1, 42, "79991112233", "3"); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	link, _ := st.GetByUserID(42)
	if link == nil || link.PatientID != 0 {
		t.Fatalf("check=3 unbound_fail pid=%d present=%t", linkPID(link), link != nil)
	}
}

func TestChangeNumber_DeletesPendingChoice(t *testing.T) {
	h, st := testHandler(t, []int64{10, 20}, &fakeGW{})
	h.gateway = &seqGW{lists: [][]gateway.Patient{{{PatientID: 10, FullName: "Тест Тестовый", BirthDate: "1985-01-01"}, {PatientID: 20, FullName: "Мартынов Дмитрий", BirthDate: "1980-05-02"}}}}
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	err := h.OnMessageCreated(context.Background(), &maxclient.Update{Message: &maxclient.Message{
		Sender:    &maxclient.User{UserID: 42},
		Recipient: &maxclient.Recipient{ChatID: 1, ChatType: "dialog"},
		Body:      &maxclient.MessageBody{Text: "Сменить номер"},
	}})
	if err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if _, _, _, _, ok, _ := st.PendingChoice(42, time.Now()); ok {
		t.Fatal("check=3 pending_remains")
	}
	if link, _ := st.GetByUserID(42); link != nil {
		t.Fatal("check=4 link_remains")
	}
}

const testBotToken = "test-token"

func testHandler(t *testing.T, allow []int64, gw *fakeGW) (*Handler, *storage.Storage) {
	t.Helper()
	dir := t.TempDir()
	st, err := storage.New(filepath.Join(dir, "bot.db"))
	if err != nil {
		t.Fatalf("storage_class=%s", handlerErrClass(err))
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &Handler{
		max:       &fakeMax{},
		gateway:   gw,
		storage:   st,
		LinkAllow: linkallow.New(allow),
		BotToken:  testBotToken,
	}
	return h, st
}

func TestAuthentication_PatientOutsideAllowlistNotLinked(t *testing.T) {
	gw := &fakeGW{patients: []gateway.Patient{{PatientID: 999, FullName: "Test Patient", Phone: "79990000000"}}}
	h, st := testHandler(t, []int64{100}, gw)
	fm := h.max.(*fakeMax)

	err := h.handleAuthentication(context.Background(), 1, 42, "+79990000000")
	if err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	link, err := st.GetByUserID(42)
	if err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if link != nil {
		t.Fatalf("check=3 unexpected_link pid=%d", link.PatientID)
	}
	if len(fm.messages) != 1 || !strings.Contains(fm.messages[0], botTestModeText) {
		t.Fatalf("check=4 messages_n=%d test_mode=%t", len(fm.messages), len(fm.messages) == 1 && strings.Contains(fm.messages[0], botTestModeText))
	}
}

func TestAuthentication_UnknownPhoneWithAllowlist_SameTestMode(t *testing.T) {
	gw := &fakeGW{patients: nil}
	h, st := testHandler(t, []int64{100}, gw)
	fm := h.max.(*fakeMax)

	if err := h.handleAuthentication(context.Background(), 1, 7, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	if link, _ := st.GetByUserID(7); link != nil {
		t.Fatal("check=2 must_not_link")
	}
	if len(fm.messages) != 1 || fm.messages[0] != contactNotFound {
		t.Fatalf("check=3 messages_n=%d not_found=%t", len(fm.messages), len(fm.messages) == 1 && fm.messages[0] == contactNotFound)
	}
}

func TestSendWelcome_OutsideAllowlist_NoFullName(t *testing.T) {
	h, _ := testHandler(t, []int64{100}, &fakeGW{})
	st, _ := storage.New(filepath.Join(t.TempDir(), "b.db"))
	defer st.Close()
	_ = st.LinkVerified(1, 999, "79990000000", "Secret Name", time.Now())
	link, _ := st.GetByUserID(1)
	h.storage = st
	fm := h.max.(*fakeMax)
	if err := h.sendWelcome(context.Background(), 1, link); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	if len(fm.messages) != 1 || fm.messages[0] != botTestModeText {
		t.Fatalf("check=2 messages_n=%d test_mode=%t", len(fm.messages), len(fm.messages) == 1 && fm.messages[0] == botTestModeText)
	}
}

func TestAuthentication_EmptyAllowlistDeniesLink(t *testing.T) {
	gw := &fakeGW{patients: []gateway.Patient{{PatientID: 1, FullName: "One"}}}
	h, st := testHandler(t, nil, gw)

	if err := h.handleAuthentication(context.Background(), 1, 7, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	link, _ := st.GetByUserID(7)
	if link != nil {
		t.Fatal("check=2 must_not_link_empty_allow")
	}
	fm := h.max.(*fakeMax)
	if len(fm.messages) != 1 || fm.messages[0] != botTestModeText {
		t.Fatalf("check=3 messages_n=%d test_mode=%t", len(fm.messages), len(fm.messages) == 1 && fm.messages[0] == botTestModeText)
	}
}

func TestAskWhichAdult_HidesMinorAmongThreeCards(t *testing.T) {
	today := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	patients := []gateway.Patient{
		{PatientID: 10, FullName: "Adult A", BirthDate: "2000-01-01"},
		{PatientID: 20, FullName: "Adult B", BirthDate: "1981-01-01"},
		{PatientID: 30, FullName: "Minor C", BirthDate: "2015-01-01"},
		{PatientID: 40, FullName: "Unknown D", BirthDate: ""},
	}
	minors, unknown := countHiddenByAge(today, patients)
	if minors != 1 || unknown != 1 {
		t.Fatalf("check=1 minors=%d unknown=%d", minors, unknown)
	}
	gw := &fakeGW{patients: patients[:3]}
	h, _ := testHandler(t, []int64{10, 20, 30}, gw)
	h.Now = func() time.Time { return today }
	fm := h.max.(*fakeMax)
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if len(fm.messages) != 1 {
		t.Fatalf("check=3 messages_n=%d", len(fm.messages))
	}
	list := fm.messages[0]
	hasAdultA := strings.Contains(list, "Adult A")
	hasAdultB := strings.Contains(list, "Adult B")
	hasMinor := strings.Contains(list, "Minor C")
	hasMinorYear := strings.Contains(list, "2015")
	if !hasAdultA || !hasAdultB {
		t.Fatalf("check=4 adults_flags a=%t b=%t", hasAdultA, hasAdultB)
	}
	if hasMinor || hasMinorYear {
		t.Fatalf("check=5 minor_hidden_flags minor=%t year=%t", hasMinor, hasMinorYear)
	}
}

func TestAuthenticated_LabRequestDoesNotFetchPanels(t *testing.T) {
	gw := &fakeGW{patients: []gateway.Patient{{PatientID: 100, FullName: "Allowed", BirthDate: "1985-01-01"}}, labPanels: []gateway.LabPanel{{PanelName: "CBC", TestsCount: 1}}}
	h, st := testHandler(t, []int64{100}, gw)
	if err := st.LinkVerified(55, 100, "79990000000", "Allowed", time.Now()); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	fm := h.max.(*fakeMax)
	if err := h.OnMessageCreated(context.Background(), textUpdate(55, "Мои анализы")); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if gw.labCalls != 0 {
		t.Fatalf("check=3 lab_fetch_n=%d", gw.labCalls)
	}
	scheduleCue := len(fm.messages) == 1 && strings.Contains(fm.messages[0], "расписание")
	labEmoji := len(fm.messages) == 1 && strings.Contains(fm.messages[0], "🔬")
	if !scheduleCue || labEmoji {
		t.Fatalf("check=4 messages_n=%d schedule=%t lab_emoji=%t", len(fm.messages), scheduleCue, labEmoji)
	}
}

// handlerErrClass reports only presence of an error — never raw text or structs.
func handlerErrClass(err error) string {
	if err == nil {
		return "nil"
	}
	return "err"
}
