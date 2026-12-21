package handlers

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func TestProfileLabel_FullFIOAndYear(t *testing.T) {
	got := profileLabel("Щебетова Елена Владимировна", "1986-03-15")
	want := "Щебетова Елена Владимировна, 1986"
	if got != want {
		t.Fatalf("check=1 class=label_mismatch equal=%t", got == want)
	}
	hasInitials := strings.Contains(got, "Щ.") || strings.Contains(got, "Е.")
	if hasInitials {
		t.Fatalf("check=2 class=initials_only found=%t", hasInitials)
	}
	twinA := profileLabel("Иванов Иван Иванович", "1986-01-01")
	twinB := profileLabel("Иванов Иван Иванович", "1987-01-02")
	if twinA == twinB {
		t.Fatal("check=3 class=twins_same found=true")
	}
	hasName := strings.Contains(twinA, "Иванов Иван Иванович")
	hasYear := strings.Contains(twinB, "1987")
	if !hasName || !hasYear {
		t.Fatalf("check=4 class=label_parts name=%t year=%t", hasName, hasYear)
	}
}

func TestAskWhichAdult_TwinsSameInitialsAndBirthDisambiguate(t *testing.T) {
	gw := &fakeGW{patients: []gateway.Patient{
		{PatientID: 101, FullName: "Иванов Иван Иванович", BirthDate: "1990-05-05"},
		{PatientID: 102, FullName: "Иванов Иван Иванович", BirthDate: "1990-05-05"},
	}}
	h, _ := testHandler(t, []int64{101, 102}, gw)
	fm := h.max.(*fakeMax)
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	if len(fm.messages) == 0 {
		t.Fatal("check=2 class=no_list found=true")
	}
	list := fm.messages[0]
	has101 := strings.Contains(list, "карточка 101")
	has102 := strings.Contains(list, "карточка 102")
	if !has101 || !has102 {
		t.Fatalf("check=3 class=twins_undisambiguated c101=%t c102=%t", has101, has102)
	}
	dobLeak := strings.Contains(list, "05-05") || strings.Contains(list, "05.05")
	if dobLeak {
		t.Fatalf("check=4 class=dob_leak found=%t", dobLeak)
	}
	sendCue := strings.Contains(list, "отправьте «Сменить номер»")
	clickCue := strings.Contains(list, "нажмите «Сменить номер»")
	if !sendCue || clickCue {
		t.Fatalf("check=5 class=change_number_cue send=%t click=%t", sendCue, clickCue)
	}
}

func TestHelpCommand_BeforeAndAfterLink(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	msg := &fakeMax{}
	h.max = msg

	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "/help")); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	help := msg.messages[0]
	needs := []string{"/help", "Мои карты", "Уведомления", "Акции", "Сменить номер", "lk.medkvadrat.ru"}
	for i, need := range needs {
		if !strings.Contains(help, need) {
			t.Fatalf("check=%d class=help_missing found=false", i+2)
		}
	}
	if strings.Contains(help, "Мои анализы") || strings.Contains(help, "/logout") || strings.Contains(help, "семейная карта") {
		t.Fatal("check=10 class=help_artifact found=true")
	}
	if !helpKeyboardPresent(msg) {
		t.Fatalf("check=11 class=help_keyboard found=%t", false)
	}

	if err := st.LinkVerified(7, 10, "79990000000", "Иванов Иван Иванович", h.today()); err != nil {
		t.Fatalf("check=12 class=%s", handlerErrClass(err))
	}
	msg.messages = nil
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "помощь")); err != nil {
		t.Fatalf("check=13 class=%s", handlerErrClass(err))
	}
	authOK := len(msg.messages) == 1 && strings.Contains(msg.messages[0], "Сменить номер")
	if !authOK {
		t.Fatalf("check=14 class=auth_help messages_n=%d ok=%t", len(msg.messages), authOK)
	}
	if !helpKeyboardPresent(msg) {
		t.Fatalf("check=15 class=help_keyboard found=%t", false)
	}

	msg.messages = nil
	msg.keyboards = nil
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "ПОМОЩЬ")); err != nil {
		t.Fatalf("check=16 class=%s", handlerErrClass(err))
	}
	upperOK := len(msg.messages) == 1 && strings.Contains(msg.messages[0], "записи")
	labLeak := len(msg.messages) == 1 && strings.Contains(msg.messages[0], "Мои анализы")
	if !upperOK || labLeak {
		t.Fatalf("check=17 class=uppercase_help ok=%t lab=%t messages_n=%d", upperOK, labLeak, len(msg.messages))
	}
}

func helpKeyboardPresent(fm *fakeMax) bool {
	for _, kb := range fm.keyboards {
		for _, row := range kb.rows {
			for _, btn := range row {
				if btn.Payload == helpCallbackOpen && btn.Text == helpButtonLabel {
					return true
				}
			}
		}
	}
	return false
}

func TestHelpCallback_OpenSendsHelp(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b.db")
	if err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	defer st.Close()
	fm := &fakeMax{}
	h := &Handler{max: fm, gateway: &fakeGW{}, storage: st}
	u := &maxclient.Update{
		Callback: &maxclient.Callback{CallbackID: "cb-help", Payload: helpCallbackOpen, User: &maxclient.User{UserID: 7}},
		Message:  &maxclient.Message{Recipient: &maxclient.Recipient{ChatID: 1, ChatType: "dialog"}},
	}
	if err := h.OnMessageCallback(context.Background(), u); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	helpOK := len(fm.messages) == 1 && strings.Contains(fm.messages[0], "Мои карты")
	if !helpOK {
		t.Fatalf("check=3 class=help_callback messages_n=%d ok=%t", len(fm.messages), helpOK)
	}
	if !helpKeyboardPresent(fm) {
		t.Fatalf("check=4 class=help_keyboard found=%t", false)
	}
}

func TestHelpCallback_ChatIDZero_FallsBackToUser(t *testing.T) {
	st, err := storage.New(t.TempDir() + "/b-help0.db")
	if err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	defer st.Close()
	fm := &fakeMax{}
	h := &Handler{max: fm, gateway: &fakeGW{}, storage: st}
	u := &maxclient.Update{
		Callback: &maxclient.Callback{CallbackID: "cb-help0", Payload: helpCallbackOpen, User: &maxclient.User{UserID: 9}},
		Message:  &maxclient.Message{Recipient: &maxclient.Recipient{ChatID: 0, ChatType: "dialog"}},
	}
	if err := h.OnMessageCallback(context.Background(), u); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if len(fm.messages) != 1 || !strings.Contains(fm.messages[0], "Мои карты") {
		t.Fatalf("check=3 class=help_user_fallback messages_n=%d", len(fm.messages))
	}
	byUser := len(fm.keyboards) == 1 && fm.keyboards[0].byUser && fm.keyboards[0].recipient == 9
	if !byUser {
		t.Fatalf("check=4 class=help_by_user ok=%t", byUser)
	}
}

func TestLinkedCards_RolesWithoutClosedNames(t *testing.T) {
	today := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	gw := &fakeGW{patients: []gateway.Patient{
		{PatientID: 10, FullName: "Adult Login", BirthDate: "1980-01-01"},
		{PatientID: 20, FullName: "Adult Sibling", BirthDate: "1985-01-01"},
		{PatientID: 30, FullName: "Child Notice", BirthDate: "2015-01-01"},
		{PatientID: 40, FullName: "Hidden Closed", BirthDate: "1970-01-01"},
		{PatientID: 50, FullName: "Hidden Unknown", BirthDate: ""},
	}}
	h, st := testHandler(t, []int64{10, 20, 30}, gw)
	h.Now = func() time.Time { return today }
	if err := st.LinkVerified(7, 10, "79990000000", "Adult Login", today); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	fm := h.max.(*fakeMax)
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "Мои карты")); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if len(fm.messages) != 1 {
		t.Fatalf("check=3 messages_n=%d", len(fm.messages))
	}
	body := fm.messages[0]
	loginOK := strings.Contains(body, "Adult Login") && strings.Contains(body, "ваш профиль для входа")
	siblingOK := strings.Contains(body, "Adult Sibling") && strings.Contains(body, "можно выбрать для входа")
	childOK := strings.Contains(body, "Child Notice") && strings.Contains(body, "уведомления о записи (ребёнок)")
	if !loginOK || !siblingOK || !childOK {
		t.Fatalf("check=4 roles login=%t sibling=%t child=%t", loginOK, siblingOK, childOK)
	}
	closedLeak := strings.Contains(body, "Hidden Closed") || strings.Contains(body, "Hidden Unknown")
	if closedLeak {
		t.Fatalf("check=5 class=closed_name_leak found=%t", closedLeak)
	}
	if !strings.Contains(body, "Скрыто без права или без даты рождения: 2.") {
		t.Fatalf("check=6 class=hidden_count found=false")
	}
	phoneLeak := strings.Contains(body, "7999") || strings.Contains(body, "+7")
	if phoneLeak {
		t.Fatalf("check=7 class=phone_leak found=%t", phoneLeak)
	}
}

func TestLinkedCards_RefusesWhenSourceCardGone(t *testing.T) {
	today := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	gw := &fakeGW{patients: []gateway.Patient{
		{PatientID: 20, FullName: "Adult Sibling", BirthDate: "1985-01-01"},
		{PatientID: 30, FullName: "Child Notice", BirthDate: "2015-01-01"},
	}}
	h, st := testHandler(t, []int64{10, 20, 30}, gw)
	h.Now = func() time.Time { return today }
	if err := st.LinkVerified(7, 10, "79990000000", "Adult Login", today); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	fm := h.max.(*fakeMax)
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "Мои карты")); err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if len(fm.messages) != 1 {
		t.Fatalf("check=3 messages_n=%d", len(fm.messages))
	}
	body := fm.messages[0]
	reconfirm := strings.Contains(body, "Сменить номер") && strings.Contains(body, "не показываем")
	if !reconfirm {
		t.Fatalf("check=4 class=reconfirm found=%t", reconfirm)
	}
	familyListed := strings.Contains(body, "Adult Sibling") || strings.Contains(body, "Child Notice") || strings.Contains(body, "Карты на вашем номере")
	if familyListed {
		t.Fatalf("check=5 class=family_listed found=%t", familyListed)
	}
	phoneLeak := strings.Contains(body, "7999") || strings.Contains(body, "+7")
	if phoneLeak {
		t.Fatalf("check=6 class=phone_leak found=%t", phoneLeak)
	}
}

func TestSendWelcome_Verified_HasHelpButton(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	fm := &fakeMax{}
	h.max = fm
	if err := st.LinkVerified(5, 10, "79990000000", "Иванов Иван Иванович", h.today()); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	link, err := st.GetByUserID(5)
	if err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if err := h.sendWelcome(context.Background(), 1, link); err != nil {
		t.Fatalf("check=3 class=%s", handlerErrClass(err))
	}
	if !helpKeyboardPresent(fm) {
		t.Fatalf("check=4 class=help_keyboard found=%t", false)
	}
}

func TestSendWelcome_UsesGreetingName(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	msg := &fakeMax{}
	h.max = msg
	if err := st.LinkVerified(5, 10, "79990000000", "Иванов Иван Иванович", h.today()); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	link, err := st.GetByUserID(5)
	if err != nil {
		t.Fatalf("check=2 class=%s", handlerErrClass(err))
	}
	if err := h.sendWelcome(context.Background(), 1, link); err != nil {
		t.Fatalf("check=3 class=%s", handlerErrClass(err))
	}
	greetOK := len(msg.messages) == 1 && strings.Contains(msg.messages[0], "Здравствуйте, Иван Иванович!")
	if !greetOK {
		t.Fatalf("check=4 class=welcome_greeting messages_n=%d ok=%t", len(msg.messages), greetOK)
	}
	surnameDump := len(msg.messages) == 1 && strings.Contains(msg.messages[0], "Иванов Иван Иванович!")
	if surnameDump {
		t.Fatalf("check=5 class=surname_in_greeting found=%t", surnameDump)
	}
}

func TestHandleAuthentication_GatewayError_NoRawLeakInLogs(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	secret := "phone=+79991234567 code=OTP-SECRET raw=boom"
	gw := &fakeGW{searchErr: errors.New("gateway failed " + secret)}
	h, _ := testHandler(t, []int64{10}, gw)
	if err := h.handleAuthentication(context.Background(), 1, 42, "+79991112233"); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	out := buf.String()
	classOK := strings.Contains(out, "class=gateway_error")
	userOK := strings.Contains(out, "user=42")
	if !classOK || !userOK {
		t.Fatalf("check=2 class=safe_log class_ok=%t user_ok=%t", classOK, userOK)
	}
	for i, leak := range []string{secret, "+79991234567", "OTP-SECRET", "gateway failed"} {
		if strings.Contains(out, leak) {
			t.Fatalf("check=%d class=pii_in_log found=%t", i+3, true)
		}
	}
}

func TestHelpTriggers_SpacesAndSeasonFlag(t *testing.T) {
	h, _ := testHandler(t, []int64{10}, &fakeGW{})
	msg := &fakeMax{}
	h.max = msg

	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "  Помощь  ")); err != nil {
		t.Fatalf("check=1 class=%s", handlerErrClass(err))
	}
	if len(msg.messages) != 1 || !strings.Contains(msg.messages[0], "Мои карты") {
		t.Fatalf("check=2 class=help_spaces messages_n=%d", len(msg.messages))
	}
	if strings.Contains(msg.messages[0], "С Новым годом!") {
		t.Fatal("check=3 class=season_off found=true")
	}

	h.SeasonalNY = true
	msg.messages = nil
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "/help")); err != nil {
		t.Fatalf("check=4 class=%s", handlerErrClass(err))
	}
	seasonOK := len(msg.messages) == 1 &&
		strings.Contains(msg.messages[0], "С Новым годом!") &&
		strings.Contains(msg.messages[0], "Каширка") &&
		!strings.Contains(msg.messages[0], "наступающим")
	if !seasonOK {
		t.Fatalf("check=5 class=season_on ok=%t messages_n=%d", seasonOK, len(msg.messages))
	}
}

func textUpdate(userID int64, text string) *maxclient.Update {
	return &maxclient.Update{Message: &maxclient.Message{
		Sender:    &maxclient.User{UserID: userID},
		Recipient: &maxclient.Recipient{ChatID: 1, ChatType: "dialog"},
		Body:      &maxclient.MessageBody{Text: text},
	}}
}
