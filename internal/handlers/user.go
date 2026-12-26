package handlers

import (
	"bytes"
	"compress/zlib"
	"context"
	_ "embed"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"strings"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"

	"gemfactory/internal/model"
	"gemfactory/internal/service"
	"gemfactory/internal/settings"
)

const (
	widgetMaxHTMLBytes = 32768
	widgetMaxZlibBytes = 4096
)

//go:embed widgets/releases.html
var releasesWidgetSource string

var releasesWidgetTmpl = template.Must(template.New("releases.html").Parse(releasesWidgetSource))

type widgetItem struct {
	Meta   string
	Name   string
	Detail string
	YT     string
	SP     string
}

type releasesWidgetData struct {
	Title string
	Count int
	Items []widgetItem
}

type UserHandlers struct {
	*BaseHandler
}

func NewUserHandlers(base *BaseHandler) *UserHandlers {
	return &UserHandlers{BaseHandler: base}
}

func (h *UserHandlers) Start(ctx context.Context, message *telego.Message) {
	text := "Welcome! Please choose a month:"
	_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, text, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) Help(ctx context.Context, message *telego.Message) {
	text := "<b>Commands:</b>\n\n" +
		"<code>/clip</code> &lt;url&gt; &lt;start&gt; &lt;end&gt; [720p] [hq] - Cut video clip\n" +
		"<code>/gif</code> &lt;url&gt; &lt;start&gt; &lt;end&gt; [720p] [hq] - Cut clip without audio\n" +
		"<code>/subs</code> &lt;url&gt; &lt;start&gt; &lt;end&gt; [lang] [720p] [hq] [nollm] - Cut clip with subtitles\n" +
		"<code>/mp3</code> &lt;url&gt; [start] [end] - Extract audio track\n" +
		"/month [month] [year] [-f|-m] - Releases for a month\n" +
		"<code>/search</code> &lt;artist&gt; - Search releases by artist\n" +
		"/artists - List tracked artists\n" +
		"\nDirect links: Send TikTok, YouTube Shorts, Instagram or X posts (photos and videos) directly.\n" +
		"X captions: Add <code>ru</code> or <code>en</code> after the link to translate, e.g. <code>&lt;url&gt; en</code>\n" +
		"Topic help: <code>/help clip</code>, <code>/help subs</code>, etc.\n\n" +
		"Admin: @" + html.EscapeString(strings.TrimPrefix(h.Config.AdminUsername, "@"))
	_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, text, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) Month(ctx context.Context, message *telego.Message) {
	parts := strings.Fields(message.Text)
	if len(parts) < 2 {
		_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, "Please choose a month:", h.Keyboard.GetMainKeyboard())
		return
	}

	month, year, femaleOnly, maleOnly, ok := parseMonthArgs(parts[1:])
	if !ok {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /month &lt;month&gt; [year] [-f|-m], e.g. /month march 2025 -f")
		return
	}
	if model.MonthNumber(month) == 0 {
		_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, "Unknown month. Use a full English name, e.g. /month march", h.Keyboard.GetMainKeyboard())
		return
	}

	monthQuery := month
	if year != "" {
		monthQuery = month + "-" + year
	}

	list, err := h.Services.Release.GetReleasesForMonth(ctx, monthQuery, femaleOnly, maleOnly)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Error retrieving releases")
		return
	}
	_ = h.sendList(ctx, message.Chat, func() releasesWidgetData { return releasesWidget(list) }, list.HTML, h.Keyboard.GetMainKeyboard())
}

func parseMonthArgs(args []string) (month, year string, femaleOnly, maleOnly, ok bool) {
	var words []string
	for _, arg := range args {
		switch arg {
		case "-f":
			femaleOnly = true
		case "-m":
			maleOnly = true
		default:
			words = append(words, arg)
		}
	}
	if len(words) == 0 || len(words) > 2 || len(words) == 2 && !isYear(words[1]) {
		return "", "", false, false, false
	}
	if len(words) == 2 {
		year = words[1]
	}
	return strings.ToLower(words[0]), year, femaleOnly, maleOnly, true
}

// HandleMonthCallback shows releases for the "month_<name>" callback data.
func (h *UserHandlers) HandleMonthCallback(ctx context.Context, callback *telego.CallbackQuery) error {
	if callback.Message == nil {
		return fmt.Errorf("callback query message is nil")
	}
	month := strings.TrimPrefix(callback.Data, "month_")
	list, err := h.Services.Release.GetReleasesForMonth(ctx, month, false, false)
	if err != nil {
		h.HandleError(ctx, callback.Message.GetChat().ID, err, "Error retrieving releases")
		return nil
	}
	return h.sendList(ctx, callback.Message.GetChat(), func() releasesWidgetData { return releasesWidget(list) }, list.HTML, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) Artists(ctx context.Context, message *telego.Message) {
	list, err := h.Services.Artist.Active(ctx)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Error retrieving artist list")
		return
	}
	_ = h.sendList(ctx, message.Chat, func() releasesWidgetData { return artistsWidget(list) }, list.HTML, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) Search(ctx context.Context, message *telego.Message) {
	artist := commandArgs(message.Text)
	if artist == "" {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /search &lt;artist_name&gt;")
		return
	}

	list, err := h.Services.Release.GetByArtist(ctx, artist)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Search error")
		return
	}
	_ = h.sendList(ctx, message.Chat, func() releasesWidgetData { return releasesWidget(list) }, list.HTML, nil)
}

func (h *UserHandlers) sendList(ctx context.Context, chat telego.Chat, data func() releasesWidgetData, text func() string, markup telego.ReplyMarkup) error {
	if h.sendReleasesWidget(ctx, chat, data, markup) {
		return nil
	}
	return h.TG.SendMessageWithMarkup(ctx, chat.ID, text(), markup)
}

func (h *UserHandlers) sendReleasesWidget(ctx context.Context, chat telego.Chat, data func() releasesWidgetData, markup telego.ReplyMarkup) bool {
	if chat.Type != telego.ChatTypePrivate || !h.Services.Settings.Bool(ctx, settings.WidgetReleasesEnabled) {
		return false
	}

	htmlStr, err := renderReleasesWidget(data())
	if err != nil {
		h.Logger.Debug("Skipping releases widget", slog.Any("error", err))
		return false
	}

	_, err = h.TG.SendWidget(ctx, &telego.SendWidgetParams{
		ChatID:      telegoutil.ID(chat.ID),
		HTML:        htmlStr,
		ReplyMarkup: markup,
	})
	if err != nil {
		h.Logger.Warn("SendWidget failed, falling back to text", slog.Any("error", err))
		return false
	}
	return true
}

func renderReleasesWidget(data releasesWidgetData) (string, error) {
	var buf bytes.Buffer
	if err := releasesWidgetTmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	if buf.Len() == 0 || buf.Len() > widgetMaxHTMLBytes {
		return "", fmt.Errorf("widget HTML size %d exceeds limit %d", buf.Len(), widgetMaxHTMLBytes)
	}
	if zlen := zlibCompressedLen(buf.Bytes()); zlen > widgetMaxZlibBytes {
		return "", fmt.Errorf("widget zlib size %d exceeds limit %d", zlen, widgetMaxZlibBytes)
	}
	return buf.String(), nil
}

func zlibCompressedLen(b []byte) int {
	var out bytes.Buffer
	w, err := zlib.NewWriterLevel(&out, zlib.BestCompression)
	if err != nil {
		return len(b)
	}
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Len()
}

func releasesWidget(list service.ReleaseList) releasesWidgetData {
	data := releasesWidgetData{Title: list.Title, Count: len(list.Lines)}
	for _, l := range list.Lines {
		data.Items = append(data.Items, widgetItem{
			Meta:   l.Date,
			Name:   l.Artist,
			Detail: strings.ReplaceAll(l.Detail, " | ", " · "),
			YT:     l.MV,
			SP:     l.Spotify,
		})
	}
	return data
}

func artistsWidget(list service.ArtistList) releasesWidgetData {
	data := releasesWidgetData{Title: "Tracked Artists", Count: len(list.Female) + len(list.Male)}
	for _, name := range list.Female {
		data.Items = append(data.Items, widgetItem{Meta: "F", Name: name})
	}
	for _, name := range list.Male {
		data.Items = append(data.Items, widgetItem{Meta: "M", Name: name})
	}
	return data
}
