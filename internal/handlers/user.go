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
	"time"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"

	"gemfactory/internal/model"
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
		"/metrics - Show system metrics\n" +
		"\nDirect links: Send TikTok, YouTube Shorts, Instagram or X posts (photos and videos) directly.\n" +
		"Topic help: <code>/help clip</code>, <code>/help subs</code>, etc.\n\n" +
		fmt.Sprintf("Admin: @%s", h.Config.AdminUsername)
	_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, text, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) Month(ctx context.Context, message *telego.Message) {
	parts := strings.Fields(message.Text)
	if len(parts) < 2 {
		_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, "Please choose a month:", h.Keyboard.GetMainKeyboard())
		return
	}

	args := parts[1:]
	month := strings.ToLower(args[0])
	if model.MonthNumber(month) == 0 {
		_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, "Unknown month. Use a full English name, e.g. /month march", h.Keyboard.GetMainKeyboard())
		return
	}
	femaleOnly := false
	maleOnly := false
	year := ""

	for i, arg := range args[1:] {
		switch arg {
		case "-f":
			femaleOnly = true
		case "-m":
			maleOnly = true
		default:
			if year == "" && i == 0 {
				year = arg
			}
		}
	}

	monthQuery := month
	if year != "" {
		monthQuery = fmt.Sprintf("%s-%s", month, year)
	}

	response, err := h.Services.Release.GetReleasesForMonth(ctx, monthQuery, femaleOnly, maleOnly)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Error retrieving releases")
		return
	}

	if h.sendReleasesWidget(ctx, message, parseReleasesWidgetData(response), h.Keyboard.GetMainKeyboard()) {
		return
	}
	_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, response, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) HandleMonthCallback(ctx context.Context, callback *telego.CallbackQuery) error {
	if callback != nil && callback.Message != nil {
		chat := callback.Message.GetChat()
		if chat.Type == telego.ChatTypePrivate && h.Services != nil && h.Services.Settings != nil && h.Services.Settings.Bool(ctx, settings.WidgetReleasesEnabled) {
			month := strings.TrimPrefix(callback.Data, "month_")
			monthWithYear := fmt.Sprintf("%s-%d", month, time.Now().Year())
			releases, err := h.Services.Release.GetReleasesForMonth(ctx, monthWithYear, false, false)
			if err != nil {
				return fmt.Errorf("failed to get releases for month %s: %w", monthWithYear, err)
			}
			if releases != "" {
				if h.sendReleasesWidget(ctx, &telego.Message{Chat: chat}, parseReleasesWidgetData(releases), h.Keyboard.GetMainKeyboard()) {
					return nil
				}
				return h.TG.SendMessageWithMarkup(ctx, chat.ID, releases, h.Keyboard.GetMainKeyboard())
			}
		}
	}
	return h.Keyboard.HandleMonthCallback(ctx, callback)
}

func (h *UserHandlers) Artists(ctx context.Context, message *telego.Message) {
	response, err := h.Services.Artist.FormatList(ctx)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Error retrieving artist list")
		return
	}
	if h.sendReleasesWidget(ctx, message, parseArtistsWidgetData(response), h.Keyboard.GetMainKeyboard()) {
		return
	}
	_ = h.TG.SendMessageWithMarkup(ctx, message.Chat.ID, response, h.Keyboard.GetMainKeyboard())
}

func (h *UserHandlers) Search(ctx context.Context, message *telego.Message) {
	parts := strings.SplitN(message.Text, " ", 2)
	if len(parts) < 2 {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /search <artist_name>")
		return
	}

	artistName := strings.TrimSpace(parts[1])
	response, err := h.Services.Release.GetByArtist(ctx, artistName)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Search error")
		return
	}
	if h.sendReleasesWidget(ctx, message, parseReleasesWidgetData(response), nil) {
		return
	}
	_ = h.TG.SendMessage(ctx, message.Chat.ID, response)
}

func (h *UserHandlers) Metrics(ctx context.Context, message *telego.Message) {
	fCount, mCount, tCount, _ := h.Services.Artist.GetCounts(ctx)
	rCount, _ := h.Services.Release.GetTotalReleaseCount(ctx)

	text := fmt.Sprintf("<b>GemFactory Metrics:</b>\n\n"+
		"Total Artists: %d\n"+
		"Female: %d\n"+
		"Male: %d\n\n"+
		"Total Releases: %d",
		tCount, fCount, mCount, rCount)

	_ = h.TG.SendMessage(ctx, message.Chat.ID, text)
}

func (h *UserHandlers) sendReleasesWidget(ctx context.Context, message *telego.Message, data releasesWidgetData, markup telego.ReplyMarkup) bool {
	if message == nil || message.Chat.Type != telego.ChatTypePrivate || h.TG == nil {
		return false
	}
	if h.Services == nil || h.Services.Settings == nil || !h.Services.Settings.Bool(ctx, settings.WidgetReleasesEnabled) {
		return false
	}

	htmlStr, err := renderReleasesWidget(data)
	if err != nil {
		if h.Logger != nil {
			h.Logger.Debug("Skipping releases widget", slog.Any("error", err))
		}
		return false
	}

	_, err = h.TG.SendWidget(ctx, &telego.SendWidgetParams{
		ChatID:      telegoutil.ID(message.Chat.ID),
		HTML:        htmlStr,
		ReplyMarkup: markup,
	})
	if err != nil {
		if h.Logger != nil {
			h.Logger.Warn("SendWidget failed, falling back to text", slog.Any("error", err))
		}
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

func parseReleasesWidgetData(response string) releasesWidgetData {
	header, body, _ := strings.Cut(response, "\n\n")
	title := strings.TrimSuffix(strings.TrimSpace(header), ":")

	var items []widgetItem
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "No releases found" {
			continue
		}
		items = append(items, parseReleaseLine(line))
	}
	return releasesWidgetData{Title: title, Count: len(items), Items: items}
}

func parseReleaseLine(line string) widgetItem {
	date, rest, ok := strings.Cut(line, " | <b>")
	if !ok {
		return widgetItem{Name: html.UnescapeString(line)}
	}
	artist, after, ok := strings.Cut(rest, "</b>")
	if !ok {
		return widgetItem{Name: html.UnescapeString(line)}
	}
	after = strings.TrimPrefix(after, " | ")

	var yt, sp string
	if idx := strings.LastIndex(after, " | <a href=\""); idx != -1 {
		yt, sp = extractReleaseLinks(after[idx+3:])
		after = after[:idx]
	} else if strings.HasPrefix(after, "<a href=\"") {
		yt, sp = extractReleaseLinks(after)
		after = ""
	}

	return widgetItem{
		Meta:   date,
		Name:   html.UnescapeString(artist),
		Detail: html.UnescapeString(strings.ReplaceAll(after, " | ", " · ")),
		YT:     yt,
		SP:     sp,
	}
}

func extractReleaseLinks(s string) (yt, sp string) {
	for _, part := range strings.Split(s, " / ") {
		hrefRest, ok := strings.CutPrefix(part, `<a href="`)
		if !ok {
			continue
		}
		href, label, ok := strings.Cut(hrefRest, `">`)
		if !ok {
			continue
		}
		href = html.UnescapeString(href)
		switch label {
		case "YT</a>":
			yt = href
		case "SP</a>":
			sp = href
		}
	}
	return yt, sp
}

func parseArtistsWidgetData(response string) releasesWidgetData {
	var items []widgetItem
	items = append(items, extractArtistGroup(response, "<b>Female Artists:</b>\n", "F")...)
	items = append(items, extractArtistGroup(response, "<b>Male Artists:</b>\n", "M")...)
	return releasesWidgetData{Title: "Tracked Artists", Count: len(items), Items: items}
}

func extractArtistGroup(s, header, tag string) []widgetItem {
	_, rest, ok := strings.Cut(s, header)
	if !ok {
		return nil
	}
	line, _, _ := strings.Cut(rest, "\n")
	inner, ok := strings.CutPrefix(line, "<code>")
	if !ok {
		return nil
	}
	inner, ok = strings.CutSuffix(inner, "</code>")
	if !ok {
		return nil
	}
	var items []widgetItem
	for _, name := range strings.Split(inner, ", ") {
		if name = strings.TrimSpace(name); name != "" {
			items = append(items, widgetItem{Meta: tag, Name: html.UnescapeString(name)})
		}
	}
	return items
}
