package telegram

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/vokomarov/home-exporter/config"
)

var Bot *BotService

type BotService struct {
	mu            sync.Mutex
	client        *tgbotapi.BotAPI
	enableWebhook bool
}

// redact hides the token in errors; request errors embed the API URL.
func redact(err error, token string) string {
	return strings.ReplaceAll(err.Error(), token, "<token>")
}

func NewBot() (*BotService, error) {
	return newBot(config.Global.TelegramBotToken, tgbotapi.APIEndpoint)
}

func newBot(token, endpoint string) (*BotService, error) {
	var err error

	b := BotService{}

	// Timeout keeps a hung request from holding bot.mu forever.
	b.client, err = tgbotapi.NewBotAPIWithClient(token, endpoint, &http.Client{Timeout: 15 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("creating telegram bot instance: %s", redact(err, token))
	}

	b.client.Debug = false
	b.enableWebhook = false

	log.Printf("Telegram Bot: authorized on account %s", b.client.Self.UserName)

	return &b, nil
}

func (bot *BotService) Listen() error {
	if !bot.enableWebhook {
		return nil
	}

	if err := bot.setWebhook(""); err != nil {
		return fmt.Errorf("set webhook: %s", redact(err, bot.client.Token))
	}

	bot.webhookListen(func(update tgbotapi.Update) {
		log.Printf("%+v\n", update)
	})

	return nil
}

func (bot *BotService) Send(message string, chatId int64) error {
	bot.mu.Lock()
	defer bot.mu.Unlock()

	if _, err := bot.client.Send(tgbotapi.MessageConfig{
		BaseChat: tgbotapi.BaseChat{
			ChatID: chatId,
		},
		Text:      message,
		ParseMode: "HTML",
	}); err != nil {
		return fmt.Errorf("telegram bot send message failed: %s", redact(err, bot.client.Token))
	}

	return nil
}

func (bot *BotService) webhookListen(handler func(update tgbotapi.Update)) {
	updates := bot.client.ListenForWebhook("/" + bot.client.Token)

	go http.ListenAndServe("0.0.0.0:80", nil)

	for update := range updates {
		handler(update)
	}
}

func (bot *BotService) setWebhook(url string) error {
	wh, err := tgbotapi.NewWebhook(fmt.Sprintf("%s/%s", url, bot.client.Token))
	if err != nil {
		return fmt.Errorf("creating webhook instance: %s", redact(err, bot.client.Token))
	}

	if _, err := bot.client.Request(wh); err != nil {
		return fmt.Errorf("making API request to set webhook")
	}

	var info tgbotapi.WebhookInfo

	if info, err = bot.client.GetWebhookInfo(); err != nil {
		return fmt.Errorf("reading webhook info: %s", redact(err, bot.client.Token))
	}

	if info.LastErrorDate != 0 {
		return fmt.Errorf("error on setting webhook: %s", info.LastErrorMessage)
	}

	log.Printf("Telegram Bot: webhook has been set")

	return nil
}
