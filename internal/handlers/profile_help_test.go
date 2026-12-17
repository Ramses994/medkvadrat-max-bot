package handlers

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/storage"
)

func TestProfileLabel_FullFIOAndYear(t *testing.T) {
	got := profileLabel("Щебетова Елена Владимировна", "1986-03-15")
	want := "Щебетова Елена Владимировна, 1986"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if strings.Contains(got, "Щ.") || strings.Contains(got, "Е.") {
		t.Fatalf("must not use initials-only label: %q", got)
	}
	twinA := profileLabel("Иванов Иван Иванович", "1986-01-01")
	twinB := profileLabel("Иванов Иван Иванович", "1987-01-02")
	if twinA == twinB {
		t.Fatalf("profiles with different birth years must differ: %q vs %q", twinA, twinB)
	}
	if !strings.Contains(twinA, "Иванов Иван Иванович") || !strings.Contains(twinB, "1987") {
		t.Fatalf("labels=%q %q", twinA, twinB)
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
		t.Fatal(err)
	}
	if len(fm.messages) == 0 {
		t.Fatal("no list")
	}
	list := fm.messages[0]
	if !strings.Contains(list, "карточка 101") || !strings.Contains(list, "карточка 102") {
		t.Fatalf("twins must be disambiguated without full DOB: %q", list)
	}
	if strings.Contains(list, "05-05") || strings.Contains(list, "05.05") {
		t.Fatalf("full birth date leaked before verification: %q", list)
	}
	if !strings.Contains(list, "отправьте «Сменить номер»") || strings.Contains(list, "нажмите «Сменить номер»") {
		t.Fatalf("must say отправьте, not нажмите: %q", list)
	}
}

func TestHelpCommand_BeforeAndAfterLink(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	msg := &fakeMax{}
	h.max = msg

	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "/help")); err != nil {
		t.Fatal(err)
	}
	help := msg.messages[0]
	for _, need := range []string{"/help", "Включить уведомления", "Отключить уведомления", "Отписаться от акций", "отправьте контакт", "году рождения", "записи"} {
		if !strings.Contains(help, need) {
			t.Fatalf("help missing %q in %q", need, help)
		}
	}
	if strings.Contains(help, "Мои анализы") {
		t.Fatal("help must not advertise lab results")
	}
	if !helpKeyboardPresent(msg) {
		t.Fatalf("/help must include ПОМОЩЬ button: keyboards=%v", msg.keyboards)
	}

	if err := st.LinkVerified(7, 10, "79990000000", "Иванов Иван Иванович", h.today()); err != nil {
		t.Fatal(err)
	}
	msg.messages = nil
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "помощь")); err != nil {
		t.Fatal(err)
	}
	if len(msg.messages) != 1 || !strings.Contains(msg.messages[0], "Сменить номер") {
		t.Fatalf("auth help=%v", msg.messages)
	}
	if !helpKeyboardPresent(msg) {
		t.Fatalf("auth help must include ПОМОЩЬ button: keyboards=%v", msg.keyboards)
	}

	msg.messages = nil
	msg.keyboards = nil
	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "ПОМОЩЬ")); err != nil {
		t.Fatal(err)
	}
	if len(msg.messages) != 1 || !strings.Contains(msg.messages[0], "записи") || strings.Contains(msg.messages[0], "Мои анализы") {
		t.Fatalf("uppercase help=%v", msg.messages)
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
		t.Fatal(err)
	}
	defer st.Close()
	fm := &fakeMax{}
	h := &Handler{max: fm, gateway: &fakeGW{}, storage: st}
	u := &maxclient.Update{
		Callback: &maxclient.Callback{CallbackID: "cb-help", Payload: helpCallbackOpen, User: &maxclient.User{UserID: 7}},
		Message:  &maxclient.Message{Recipient: &maxclient.Recipient{ChatID: 1, ChatType: "dialog"}},
	}
	if err := h.OnMessageCallback(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	if len(fm.messages) != 1 || !strings.Contains(fm.messages[0], "/help") {
		t.Fatalf("help callback messages=%v", fm.messages)
	}
	if !helpKeyboardPresent(fm) {
		t.Fatalf("help callback must reattach keyboard: %v", fm.keyboards)
	}
}

func TestSendWelcome_Verified_HasHelpButton(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	fm := &fakeMax{}
	h.max = fm
	if err := st.LinkVerified(5, 10, "79990000000", "Иванов Иван Иванович", h.today()); err != nil {
		t.Fatal(err)
	}
	link, err := st.GetByUserID(5)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.sendWelcome(context.Background(), 1, link); err != nil {
		t.Fatal(err)
	}
	if !helpKeyboardPresent(fm) {
		t.Fatalf("welcome must include help button: %v", fm.keyboards)
	}
}

func TestSendWelcome_UsesGreetingName(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	msg := &fakeMax{}
	h.max = msg
	if err := st.LinkVerified(5, 10, "79990000000", "Иванов Иван Иванович", h.today()); err != nil {
		t.Fatal(err)
	}
	link, err := st.GetByUserID(5)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.sendWelcome(context.Background(), 1, link); err != nil {
		t.Fatal(err)
	}
	if len(msg.messages) != 1 || !strings.Contains(msg.messages[0], "Здравствуйте, Иван Иванович!") {
		t.Fatalf("welcome=%v", msg.messages)
	}
	if strings.Contains(msg.messages[0], "Иванов Иван Иванович!") {
		t.Fatalf("welcome must not dump surname in greeting: %q", msg.messages[0])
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
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "class=gateway_error") || !strings.Contains(out, "user=42") {
		t.Fatalf("expected safe class log, got %q", out)
	}
	for _, leak := range []string{secret, "+79991234567", "OTP-SECRET", "gateway failed"} {
		if strings.Contains(out, leak) {
			t.Fatalf("sensitive value leaked %q in %q", leak, out)
		}
	}
}

func textUpdate(userID int64, text string) *maxclient.Update {
	return &maxclient.Update{Message: &maxclient.Message{
		Sender:    &maxclient.User{UserID: userID},
		Recipient: &maxclient.Recipient{ChatID: 1, ChatType: "dialog"},
		Body:      &maxclient.MessageBody{Text: text},
	}}
}
