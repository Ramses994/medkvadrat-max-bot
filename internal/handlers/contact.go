package handlers

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/medkvadrat/medkvadrat-max-bot/internal/displayname"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/gateway"
	"github.com/medkvadrat/medkvadrat-max-bot/internal/maxclient"
)

const (
	contactButton      = maxclient.ContactButtonText
	contactGreeting    = "Здравствуйте! Я бот сети клиник МедКвадрат.\n\nЧтобы получать сообщения о записи, подтвердите номер кнопкой ниже.\n\nПосле привязки: «Помощь», «Мои карты», «Сменить номер»."
	contactTypedPhone  = "Чтобы подтвердить номер, нажмите кнопку „Поделиться контактом“ ниже"
	contactNotOwn      = "Отправьте, пожалуйста, свой контакт кнопкой ниже"
	contactNotFound    = "По этому номеру не нашли пациента. Обратитесь в регистратуру: +7 (499) 288-88-14"
	cardsAccessRevoked = "Профиль для входа больше не найден на подтверждённом номере.\n" +
		"Карты по этому номеру не показываем.\n" +
		"Напишите «Сменить номер» и подтвердите контакт ещё раз."
	helpButtonLabel  = "ПОМОЩЬ"
	helpCallbackOpen = "help:open"
	helpText         = "Я бот клиник МедКвадрат. Напоминания о записи в расписание.\n\n" +
		"• «Мои карты» — посмотреть профили на вашем номере\n" +
		"• «Уведомления» — включить или отключить напоминания о записи\n" +
		"• «Акции» — отписаться от рекламных рассылок\n" +
		"• «Сменить номер» — отвязать текущий профиль\n\n" +
		"Анализы и PDF обследований — в Личном кабинете на сайте (lk.medkvadrat.ru).\n" +
		"Справка: «Помощь» или /help."
	seasonalGreeting = "🎄 С Новым годом! Желаем здоровья вам и вашим близким."
	seasonalSchedule = "График работы в праздники (31.12 – 10.01):\n" +
		"• Каширка: 31.12 до 15:00, 01.01 — вых., 02–10.01 10:00–18:00\n" +
		"• Ландышевая: 31.12 до 14:00, 01–02.01 — вых., 03–10.01 10:00–18:00\n" +
		"• Воротынская: 31.12 до 15:00, 01.01 — вых., 02–10.01 10:00–18:00\n" +
		"Тел.: +7 (499) 288-88-14"
)

func helpInlineKeyboard() [][]maxclient.CallbackButton {
	return [][]maxclient.CallbackButton{{
		{Type: "callback", Text: helpButtonLabel, Payload: helpCallbackOpen},
	}}
}

func (h *Handler) helpBody() string {
	text := helpText
	if h != nil && h.SeasonalNY {
		text += "\n\n" + seasonalGreeting + "\n\n" + seasonalSchedule
	}
	return text
}

func (h *Handler) sendHelp(ctx context.Context, chatID int64) error {
	return h.max.SendMessageWithKeyboard(ctx, chatID, false, h.helpBody(), helpInlineKeyboard())
}

func (h *Handler) sendHelpToUser(ctx context.Context, userID int64) error {
	return h.max.SendMessageWithKeyboard(ctx, userID, true, h.helpBody(), helpInlineKeyboard())
}

func (h *Handler) sendLinkedGreeting(ctx context.Context, chatID int64, text string) error {
	return h.max.SendMessageWithKeyboard(ctx, chatID, false, text, helpInlineKeyboard())
}

func (h *Handler) onHelpCallback(ctx context.Context, callbackID string, chatID, userID int64) error {
	if err := h.max.AnswerCallback(ctx, callbackID, ""); err != nil {
		return err
	}
	if chatID != 0 {
		return h.sendHelp(ctx, chatID)
	}
	if userID != 0 {
		return h.sendHelpToUser(ctx, userID)
	}
	return nil
}

func (h *Handler) today() time.Time {
	loc, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		loc = time.FixedZone("MSK", 3*3600)
	}
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	return now.In(loc)
}

func (h *Handler) askContact(ctx context.Context, chatID int64, text string) error {
	return h.max.SendContactRequest(ctx, chatID, text, contactButton)
}

func (h *Handler) handleContact(ctx context.Context, chatID, userID int64, msg *maxclient.Message) error {
	if h.ContactDebug && msg.Body != nil {
		log.Printf("contact shape user=%d %s", userID, maxclient.DescribeAttachments(msg.Body.Attachments))
	}
	phone, outcome, hashCheck := contactPhone(msg, userID, h.BotToken)
	if h.ContactDebug && hashCheck != "" {
		log.Printf("contact hash user=%d hash_check=%s", userID, hashCheck)
	}
	if outcome == "not_found" {
		h.logLink(userID, 0, outcome)
		return h.max.SendMessage(ctx, chatID, contactNotFound)
	}
	if outcome != "ok" {
		h.logLink(userID, 0, outcome)
		return h.askContact(ctx, chatID, contactNotOwn)
	}
	return h.handleAuthentication(ctx, chatID, userID, phone)
}

func contactPhone(msg *maxclient.Message, senderID int64, token string) (string, string, string) {
	if msg == nil || msg.Body == nil || senderID <= 0 {
		return "", "contact_not_own", ""
	}
	for _, att := range msg.Body.Attachments {
		if att.Type != "contact" || len(att.Payload) == 0 {
			continue
		}
		var payload struct {
			VcfInfo string `json:"vcf_info"`
			Hash    string `json:"hash"`
			MaxInfo *struct {
				UserID int64 `json:"user_id"`
			} `json:"max_info"`
		}
		if err := json.Unmarshal(att.Payload, &payload); err != nil {
			return "", "contact_not_own", "fail"
		}
		ok, how, verified := checkContactHash(token, payload.VcfInfo, payload.Hash)
		if !ok {
			return "", "contact_not_own", how
		}
		if payload.MaxInfo != nil && payload.MaxInfo.UserID != senderID {
			return "", "contact_not_own", how
		}
		numbers, sawTEL := distinctPhones(verified)
		if len(numbers) == 1 {
			return numbers[0], "ok", how
		}
		if len(numbers) == 0 && sawTEL {
			return "", "not_found", how
		}
		return "", "contact_not_own", how
	}
	return "", "contact_not_own", ""
}

func distinctPhones(vcf string) (phones []string, sawTEL bool) {
	seen := map[string]struct{}{}
	for _, line := range strings.Split(vcf, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" {
			continue
		}
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "TEL") {
			continue
		}
		sawTEL = true
		_, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		phone := normalizePhone(value)
		if phone == "" {
			continue
		}
		if _, ok := seen[phone]; ok {
			continue
		}
		seen[phone] = struct{}{}
		phones = append(phones, phone)
	}
	return phones, sawTEL
}

func filterAdults(today time.Time, patients []gateway.Patient) []gateway.Patient {
	out := make([]gateway.Patient, 0, len(patients))
	for _, p := range patients {
		if adult(p.BirthDate, today) {
			out = append(out, p)
		}
	}
	return out
}

// countHiddenByAge splits non-adult cards into confirmed minors vs unparseable/unknown age.
// Both stay excluded from the self-link chooser.
func countHiddenByAge(today time.Time, patients []gateway.Patient) (minors, unknownAge int) {
	for _, p := range patients {
		switch birthAgeClass(p.BirthDate, today) {
		case birthAgeAdult:
			continue
		case birthAgeMinor:
			minors++
		default:
			unknownAge++
		}
	}
	return minors, unknownAge
}

const (
	birthAgeAdult   = "adult"
	birthAgeMinor   = "minor"
	birthAgeUnknown = "unknown"
)

func birthAgeClass(birth string, today time.Time) string {
	birth = strings.TrimSpace(birth)
	if len(birth) < 10 {
		return birthAgeUnknown
	}
	born, err := time.ParseInLocation("2006-01-02", birth[:10], today.Location())
	if err != nil {
		return birthAgeUnknown
	}
	age := today.Year() - born.Year()
	if today.Month() < born.Month() || (today.Month() == born.Month() && today.Day() < born.Day()) {
		age--
	}
	if age < 0 {
		return birthAgeUnknown
	}
	if age >= 18 {
		return birthAgeAdult
	}
	return birthAgeMinor
}

func adult(birth string, today time.Time) bool {
	return birthAgeClass(birth, today) == birthAgeAdult
}

func profileLabel(full, birth string) string {
	return displayname.ProfileLabel(full, birth)
}

func profileLabels(patients []gateway.Patient) []string {
	refs := make([]displayname.ProfileRef, len(patients))
	for i, p := range patients {
		refs[i] = displayname.ProfileRef{
			FullName:  p.FullName,
			BirthDate: p.BirthDate,
			PatientID: int64(p.PatientID),
		}
	}
	return displayname.ProfileLabels(refs)
}

func (h *Handler) logLink(userID, patientID int64, outcome string) {
	log.Printf("link user=%d patient=%d outcome=%s", userID, patientID, outcome)
}
