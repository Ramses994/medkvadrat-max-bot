package handlers

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/apptconfirm"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
)

// callbackChatType reports a chat type only when MAX sent one.
// A missing message, recipient, or chat_type is not a group chat.
func callbackChatType(m *maxclient.Message) (string, bool) {
	if m == nil || m.Recipient == nil || m.Recipient.ChatType == "" {
		return "", false
	}
	return m.Recipient.ChatType, true
}

func reminderText(m *maxclient.Message) string {
	if m == nil || m.Body == nil {
		return ""
	}
	return strings.TrimSpace(m.Body.Text)
}

// canReplaceReminder is true only when the original reminder text is present
// and the chat is a dialog or MAX did not name the chat type.
func canReplaceReminder(m *maxclient.Message) bool {
	if reminderText(m) == "" {
		return false
	}
	chatType, present := callbackChatType(m)
	return !present || chatType == "dialog"
}

func (h *Handler) OnMessageCallback(ctx context.Context, u *maxclient.Update) error {
	if u == nil || u.Callback == nil {
		return nil
	}
	if h.KeyboardDebug || h.ContactDebug {
		log.Printf("message_callback shape %s", maxclient.DescribeUpdate(u))
	}
	if chatType, present := callbackChatType(u.Message); present && chatType != "dialog" {
		shown := chatType
		if shown == "" {
			shown = "нет"
		}
		log.Printf("message_callback skipped chat_type=%s", shown)
		return nil
	}
	cb := u.Callback
	if strings.HasPrefix(cb.Payload, "consent:") {
		var userID int64
		if cb.User != nil {
			userID = cb.User.UserID
		}
		return h.onConsentCallback(ctx, cb.CallbackID, userID, cb.Payload)
	}
	chatID := int64(0)
	if u.Message != nil && u.Message.Recipient != nil {
		chatID = u.Message.Recipient.ChatID
	}
	var userID int64
	if cb.User != nil {
		userID = cb.User.UserID
	}
	if cb.Payload == helpCallbackOpen {
		return h.onHelpCallback(ctx, cb.CallbackID, chatID, userID)
	}
	callbackID := cb.CallbackID
	answer := func(text string) error {
		return h.max.AnswerCallback(ctx, callbackID, text)
	}
	action, planningID, apptVersion, ok := apptconfirm.ParsePayload(cb.Payload)
	if !ok {
		log.Printf("message_callback bad payload chat_id=%d user_id=%d", chatID, userID)
		return answer("Не удалось обработать нажатие")
	}

	status, ok := apptconfirm.ActionToStatus(action)
	if !ok {
		log.Printf("message_callback unknown action chat_id=%d user_id=%d action=%q", chatID, userID, action)
		return answer("Не удалось обработать нажатие")
	}

	link, err := h.storage.GetByUserID(userID)
	if err != nil {
		log.Printf("message_callback storage user_id=%d: %v", userID, err)
		return answer("Произошла ошибка, попробуйте позже")
	}
	if !link.Verified() {
		return answer("Подтвердите номер кнопкой „Поделиться контактом“")
	}

	answerText := func(status string) string {
		switch status {
		case "confirmed":
			return "Спасибо, ждём вас!"
		case "declined":
			return "Спасибо, что предупредили. Мы внесли вас в лист ожидания — регистратура свяжется с вами, чтобы подобрать другое время."
		case "reschedule":
			return "Передали в регистратуру — с вами свяжутся, чтобы подобрать другое время."
		default:
			return "Принято"
		}
	}
	label := func(status string) string {
		switch status {
		case "confirmed":
			return "✅ Приду"
		case "declined":
			return "❌ Не приду"
		case "reschedule":
			return "🔄 Перенести"
		default:
			return status
		}
	}

	stored, already, stale, err := h.gateway.PostConfirmation(ctx, planningID, status, link.PatientID, apptVersion)
	if err != nil {
		log.Printf("POST confirmations planning=%d status=%s patient=%d user=%d: %v",
			planningID, status, link.PatientID, userID, err)
		return h.max.AnswerCallback(ctx, callbackID, "Не удалось сохранить, попробуйте позже или позвоните в регистратуру.")
	}
	if stored == "" {
		stored = status
	}
	note := answerText(stored)
	switch {
	case stale:
		note = "Запись изменилась — ориентируйтесь на новое напоминание или позвоните в регистратуру"
		log.Printf("POST confirmations stale planning=%d patient=%d user=%d", planningID, link.PatientID, userID)
	case already:
		note = "Ответ уже получен: " + label(stored)
		log.Printf("POST confirmations already planning=%d patient=%d user=%d status=%s", planningID, link.PatientID, userID, stored)
	default:
		log.Printf("POST confirmations ok planning=%d status=%s patient=%d user=%d", planningID, stored, link.PatientID, userID)
	}

	base := reminderText(u.Message)
	if !canReplaceReminder(u.Message) {
		return h.max.AnswerCallback(ctx, callbackID, note)
	}
	replaced := base + "\n\nВаш ответ: " + label(stored)
	if stale {
		replaced = base
	}
	if err := h.max.AnswerCallbackReplace(ctx, callbackID, note, replaced); err != nil {
		log.Printf("POST answers replace planning=%d user=%d: %v", planningID, userID, err)
		return h.max.AnswerCallback(ctx, callbackID, note)
	}
	return nil
}

func (h *Handler) sendKeyboardSmokeTest(ctx context.Context, userID int64) error {
	if userID == 0 {
		return fmt.Errorf("keyboard smoke: user_id is 0")
	}
	log.Printf("keyboard smoke: SendToUser user_id=%d", userID)
	rows := [][]maxclient.CallbackButton{{
		{Type: "callback", Text: "Да", Payload: "test:yes", Intent: "positive"},
		{Type: "callback", Text: "Нет", Payload: "test:no", Intent: "negative"},
	}}
	return h.max.SendMessageWithKeyboard(ctx, userID, true,
		"Тест inline-клавиатуры MAX (холодная доставка по user_id). Нажмите кнопку — в логах должен появиться message_callback.",
		rows)
}
