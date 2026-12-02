package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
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

func TestHelpCommand_BeforeAndAfterLink(t *testing.T) {
	h, st := testHandler(t, []int64{10}, &fakeGW{})
	msg := &fakeMax{}
	h.max = msg

	if err := h.OnMessageCreated(context.Background(), textUpdate(7, "/help")); err != nil {
		t.Fatal(err)
	}
	if len(msg.messages) != 1 || !strings.Contains(msg.messages[0], "Мои анализы") || !strings.Contains(msg.messages[0], "/help") {
		t.Fatalf("help=%v", msg.messages)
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

func textUpdate(userID int64, text string) *maxclient.Update {
	return &maxclient.Update{Message: &maxclient.Message{
		Sender:    &maxclient.User{UserID: userID},
		Recipient: &maxclient.Recipient{ChatID: 1, ChatType: "dialog"},
		Body:      &maxclient.MessageBody{Text: text},
	}}
}
