package notification

import (
	"context"
	"log"
	"strconv"
	"strings"

	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/pubsub"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/settings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/nikoksr/notify"
)

const (
	TypeTestDay  = "testday"
	TypePractice = "practice1"
	TypeQual     = "qual1"
	TypeWarnup   = "warmup"
	TypeRace     = "race1"
)

type Lister interface {
	ListUsersForSessionStarted(sessionType string) ([]settings.TelegramUser, error)
}

type Manager struct {
	ctx    context.Context
	lister Lister
	bot    *tgbotapi.BotAPI
	loc    *i18n.Localizer
}

func NewManager(ctx context.Context, bot *tgbotapi.BotAPI, lister Lister, loc *i18n.Localizer) *Manager {
	return &Manager{
		ctx:    ctx,
		bot:    bot,
		lister: lister,
		loc:    loc,
	}
}

func (m *Manager) Start(exitChan <-chan bool) {
	startedChan := pubsub.FirstDriverEnteredPubSub.Subscribe(pubsub.PubSubFirstDriverEnteredPreffix)
	endedChan := pubsub.SessionEndedPubSub.Subscribe(pubsub.PubSubSessionEndedPreffix)
	for {
		select {
		case <-exitChan:
			return
		case newSession := <-startedChan:
			if st, ok := settingsSessionType(newSession.SessionType); ok {
				log.Printf("Session to be notified started: %s -> %s\n", newSession.ServerName, newSession.SessionType)
				m.handleNotification(newSession, st)
			}
		case summary := <-endedChan:
			// the summary goes to the users notified of that kind of session
			if st, ok := settingsSessionType(summary.SessionType); ok {
				m.handleSummary(summary, st)
			}
		}
	}
}

// settingsSessionType maps an rFactor 2 session to its notification setting.
func settingsSessionType(session string) (string, bool) {
	sessionType := strings.ToLower(session)
	switch {
	case isTestDay(sessionType):
		return settings.TestDay, true
	case isPractice(sessionType):
		return settings.Practice, true
	case isQual(sessionType):
		return settings.Qual, true
	case isWarmup(sessionType):
		return settings.Warmup, true
	case isRace(sessionType):
		return settings.Race, true
	}
	return "", false
}

func (m *Manager) handleSummary(summary model.SessionSummary, sessionType string) {
	recipients, err := m.lister.ListUsersForSessionStarted(sessionType)
	if err != nil {
		log.Printf("Error listing users for session summary: %s", err.Error())
		return
	}
	log.Printf("Sending summary of %s -> %s to %d telegram users\n", summary.ServerName, summary.SessionType, len(recipients))
	if len(recipients) == 0 {
		return
	}
	subject, body := m.formatSummary(summary)
	if err := m.send(recipients, subject, body); err != nil {
		log.Printf("Error sending the session summary: %s", err.Error())
	}
}

func (m *Manager) handleNotification(newSession model.ServerStarted, sessionType string) {
	receipients, err := m.lister.ListUsersForSessionStarted(sessionType)
	log.Printf("Sending notification for %s -> %s to %d telegram users\n", newSession.ServerName, sessionType, len(receipients))
	if err != nil {
		log.Printf("Error listing users for session started: %s", err.Error())
		return
	}
	err = m.sendNotification(receipients, newSession)
	if err != nil {
		log.Printf("Error notifying users: %s", err.Error())
	}
}

func (m *Manager) sendNotification(tusers []settings.TelegramUser, newSession model.ServerStarted) error {
	msg := m.loc.MustLocalize(&i18n.LocalizeConfig{
		DefaultMessage: &i18n.Message{
			ID:    "notification.sessionStarted",
			Other: "New session started:",
		},
	})
	return m.send(tusers, msg, newSession.String())
}

func (m *Manager) send(tusers []settings.TelegramUser, subject, body string) error {
	if len(tusers) == 0 {
		return nil
	}
	tg := Telegram{}
	tg.SetClient(m.bot)
	for _, tuser := range tusers {
		chatId, _ := strconv.ParseInt(tuser.ChatID, 0, 64)
		tg.AddReceivers(chatId)
	}
	return notify.NewWithServices(tg).Send(m.ctx, subject, body)
}

func isTestDay(sessionType string) bool {
	return sessionType == TypeTestDay
}

func isPractice(sessionType string) bool {
	return sessionType == TypePractice
}

func isQual(sessionType string) bool {
	return sessionType == TypeQual
}

func isWarmup(sessionType string) bool {
	return sessionType == TypeWarnup
}

func isRace(sessionType string) bool {
	return sessionType == TypeRace
}

func isSessionToBeNotified(sessionType string) bool {
	return isTestDay(sessionType) || isPractice(sessionType) || isQual(sessionType) || isWarmup(sessionType) || isRace(sessionType)
}
