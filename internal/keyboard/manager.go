package keyboard

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"

	"gemfactory/internal/config"
	"gemfactory/internal/model"
	"gemfactory/internal/telegram"
)

type Manager struct {
	config            *config.Config
	tg                *telegram.Client
	allMonthsKeyboard telego.InlineKeyboardMarkup
}

func NewManager(tg *telegram.Client, config *config.Config) *Manager {
	k := &Manager{
		tg:     tg,
		config: config,
	}

	k.initAllMonthsKeyboard()

	return k
}

// monthButton is a "January" button with "month_january" callback data.
func monthButton(m time.Month) telego.InlineKeyboardButton {
	return telegoutil.InlineKeyboardButton(m.String()).WithCallbackData("month_" + strings.ToLower(m.String()))
}

func (k *Manager) initAllMonthsKeyboard() {
	var rows [][]telego.InlineKeyboardButton
	for i := 0; i < len(model.Months); i += 3 {
		var row []telego.InlineKeyboardButton
		for j := 0; j < 3 && i+j < len(model.Months); j++ {
			row = append(row, monthButton(time.Month(i+j+1)))
		}
		rows = append(rows, row)
	}

	rows = append(rows, telegoutil.InlineKeyboardRow(
		telegoutil.InlineKeyboardButton("Back").WithCallbackData("back_to_main"),
	))

	k.allMonthsKeyboard = *telegoutil.InlineKeyboard(rows...)
}

// GetMainKeyboard offers the previous, current and next month.
func (k *Manager) GetMainKeyboard() *telego.InlineKeyboardMarkup {
	cur := time.Now().In(k.config.Location()).Month()
	return telegoutil.InlineKeyboard(telegoutil.InlineKeyboardRow(
		monthButton((cur+10)%12+1), // previous month
		monthButton(cur),
		monthButton(cur%12+1), // next month
		telegoutil.InlineKeyboardButton("...").WithCallbackData("show_all_months"),
	))
}

func (k *Manager) GetAllMonthsKeyboard() *telego.InlineKeyboardMarkup {
	return &k.allMonthsKeyboard
}

// HandleAllMonthsCallback switches the inline keyboard to the full month grid.
func (k *Manager) HandleAllMonthsCallback(ctx context.Context, callback *telego.CallbackQuery) error {
	if callback.Message == nil {
		return fmt.Errorf("callback query message is nil")
	}
	chatID := callback.Message.GetChat().ID
	messageID := callback.Message.GetMessageID()

	return k.tg.EditMessageReplyMarkup(ctx, chatID, messageID, k.GetAllMonthsKeyboard())
}

// HandleMainCallback restores the default inline keyboard.
func (k *Manager) HandleMainCallback(ctx context.Context, callback *telego.CallbackQuery) error {
	if callback.Message == nil {
		return fmt.Errorf("callback query message is nil")
	}
	chatID := callback.Message.GetChat().ID
	messageID := callback.Message.GetMessageID()

	return k.tg.EditMessageReplyMarkup(ctx, chatID, messageID, k.GetMainKeyboard())
}
