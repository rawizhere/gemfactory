package handlers

import (
	"context"
	"html"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"log/slog"

	"github.com/mymmrac/telego"

	"gemfactory/internal/middleware"
	"gemfactory/internal/settings"
	"gemfactory/internal/translate"
)

// GrokMode is one @grok command: which prompt to load, how to frame the input text and how to call the model.
type GrokMode struct {
	key         settings.Key
	inputLabel  string
	quoteLabel  string
	temperature float32
}

var (
	GrokFactCheck = GrokMode{settings.GrokPrompt, "Текст для проверки", "Проверяемая цитата", 0.3}
	GrokRetell    = GrokMode{settings.GrokRetellPrompt, "Текст для пересказа", "Пересказываемая цитата", 0.5}
	GrokOpinion   = GrokMode{settings.GrokOpinionPrompt, "Текст для оценки", "Цитата для оценки", 0.7}
)

// grokFailReplies answer a failed model call in the prompts' dry, emoji-free voice.
var grokFailReplies = []string{
	"Что-то я завис. Спроси попозже.",
	"Мысль была, но потерялась по дороге.",
	"Сервер молчит, а без него я так себе собеседник.",
	"Не сейчас. Даже у меня бывают выходные.",
}

const (
	// maxReplyUnits stays under Telegram's limit of 4096.
	maxReplyUnits   = 4000
	grokSendTimeout = 30 * time.Second
)

type GrokHandlers struct {
	*BaseHandler
	limiter *middleware.Limiter
}

func NewGrokHandlers(base *BaseHandler) *GrokHandlers {
	return &GrokHandlers{
		BaseHandler: base,
		limiter:     middleware.NewLimiter(),
	}
}

// Run answers an @grok reply; question is the user's text after the command and may be empty.
func (h *GrokHandlers) Run(ctx context.Context, message *telego.Message, mode GrokMode, question string) {
	if message == nil || message.ReplyToMessage == nil {
		return
	}

	if !h.Services.Settings.Bool(ctx, settings.GrokEnabled) {
		return
	}

	replyMsg := message.ReplyToMessage
	replyText := replyMsg.Text
	if replyText == "" {
		replyText = replyMsg.Caption
	}
	quote := ""
	if message.Quote != nil {
		quote = message.Quote.Text
	}
	if strings.TrimSpace(replyText) == "" && strings.TrimSpace(quote) == "" {
		h.reply(ctx, message.Chat.ID, "не коменчу фотки", replyMsg.MessageID)
		return
	}

	if !h.IsAdmin(ctx, message.From) {
		rateLimit := h.Services.Settings.Int(ctx, settings.GrokRateLimit)

		userID := int64(0)
		if message.From != nil {
			userID = message.From.ID
		}

		allowed, shouldNotify := h.limiter.Check(userID, rateLimit, time.Minute)
		if !allowed {
			if shouldNotify {
				h.reply(ctx, message.Chat.ID, "Мне лень", message.MessageID)
			}
			return
		}
	}

	maxChars := h.Services.Settings.Int(ctx, settings.GrokMaxChars)
	replyText = truncateRunes(replyText, maxChars)

	// Quoting escapes quotes and line breaks, so the text cannot pose as the user's question.
	var targetText string
	if strings.TrimSpace(quote) != "" {
		targetText = mode.quoteLabel + ":\n" + strconv.Quote(truncateRunes(quote, maxChars)) + "\n\nКонтекст исходного сообщения:\n" + strconv.Quote(replyText)
	} else {
		targetText = mode.inputLabel + ":\n" + strconv.Quote(replyText)
	}
	if question != "" {
		targetText += "\n\nВопрос пользователя: " + truncateRunes(question, maxChars)
	}

	prompt := withToday(h.Services.Settings.Value(ctx, mode.key), time.Now().In(h.Config.Location()))
	cfg := translate.ResolveConfig(ctx, h.Services.Settings)

	h.TG.SendTyping(ctx, message.Chat.ID, message.MessageThreadID)

	h.background(func(appCtx context.Context) {
		callCtx, cancel := context.WithTimeout(appCtx, cfg.Timeout)
		defer cancel()
		resp, err := translate.Complete(callCtx, cfg, prompt, targetText, mode.temperature)
		if appCtx.Err() != nil {
			return
		}

		sendCtx, cancelSend := context.WithTimeout(appCtx, grokSendTimeout)
		defer cancelSend()
		if err != nil {
			h.Logger.Error("grok request failed", slog.Any("error", err), slog.String("mode", mode.key.Name))
			h.reply(sendCtx, message.Chat.ID, grokFailReplies[rand.N(len(grokFailReplies))], message.MessageID)
			return
		}
		h.reply(sendCtx, message.Chat.ID, resp, replyMsg.MessageID)
	})
}

// withToday goes last so it overrides a year written into the prompt itself.
func withToday(prompt string, now time.Time) string {
	return prompt + "\n\nСегодня " + now.Format("02.01.2006") + ". Это точная дата, она важнее любого года, указанного выше. " +
		"Сверяй с ней слова «сейчас», «сегодня» и «в этом году». Твои знания заканчиваются раньше: о том, что было после них, не выдумывай."
}

func (h *GrokHandlers) reply(ctx context.Context, chatID int64, text string, replyTo int) {
	for _, part := range splitText(text, maxReplyUnits) {
		if _, err := h.TG.SendMessageRaw(ctx, chatID, html.EscapeString(part), replyTo); err != nil {
			h.Logger.Error("failed to send grok reply", slog.Int64("chat_id", chatID), slog.Any("error", err))
			return
		}
	}
}

func splitText(s string, limit int) []string {
	var parts []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		cut := utf16Prefix(s, limit)
		if cut < len(s) {
			if i := strings.LastIndexByte(s[:cut], '\n'); i > cut/2 {
				cut = i
			} else if i := strings.LastIndexFunc(s[:cut], unicode.IsSpace); i > cut/2 {
				cut = i
			}
		}
		parts = append(parts, strings.TrimSpace(s[:cut]))
		s = s[cut:]
	}
	return parts
}

func utf16Prefix(s string, limit int) int {
	units := 0
	for i, r := range s {
		if units += max(utf16.RuneLen(r), 1); units > limit {
			return i
		}
	}
	return len(s)
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
