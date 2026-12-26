package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"log/slog"

	"github.com/mymmrac/telego"

	"gemfactory/internal/model"
	"gemfactory/internal/service"
)

const (
	addArtistUsage = "Usage: /add_artist &lt;names&gt; [-f|-m]"

	parseTimeout  = 10 * time.Minute
	noticeTimeout = 10 * time.Second
)

type AdminHandlers struct {
	*BaseHandler
}

func NewAdminHandlers(base *BaseHandler) *AdminHandlers {
	return &AdminHandlers{BaseHandler: base}
}

func (h *AdminHandlers) Admin(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "You don't have admin permissions")
		return
	}

	text := "<b>Admin Commands:</b>\n\n" +
		"/add_artist [names] [-f|-m] - Add artists\n" +
		"/remove_artist [names] - Deactivate artists\n" +
		"/export - Export artist list\n" +
		"/parse [month] [year] - Run parser\n" +
		"/metrics - Show artist and release counts"

	_ = h.TG.SendMessage(ctx, message.Chat.ID, text)
}

func (h *AdminHandlers) AddArtist(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		return
	}

	names, flag := cutLastWord(commandArgs(message.Text))
	if flag == "" {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, addArtistUsage)
		return
	}
	if flag != "-f" && flag != "-m" {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Please specify gender flag: -f or -m")
		return
	}
	artistNames := parseArtistList(names)
	if len(artistNames) == 0 {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, addArtistUsage)
		return
	}

	count, err := h.Services.Artist.Add(ctx, artistNames, flag == "-f")
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Failed to add artists")
		return
	}

	_ = h.TG.SendMessage(ctx, message.Chat.ID, fmt.Sprintf("Added artists: %d", count))
}

func (h *AdminHandlers) RemoveArtist(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		return
	}

	artistNames := parseArtistList(commandArgs(message.Text))
	if len(artistNames) == 0 {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /remove_artist &lt;names&gt;")
		return
	}

	count, err := h.Services.Artist.Deactivate(ctx, artistNames)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Failed to deactivate artists")
		return
	}

	_ = h.TG.SendMessage(ctx, message.Chat.ID, fmt.Sprintf("Deactivated artists: %d", count))
}

func (h *AdminHandlers) Parse(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		return
	}

	args := strings.Fields(message.Text)[1:]
	now := time.Now().In(h.Config.Location())
	query, year := strings.ToLower(now.Month().String())+"-"+strconv.Itoa(now.Year()), ""
	switch {
	case len(args) == 1 && isYear(args[0]):
		query, year = args[0], args[0]
	case len(args) == 1 && model.MonthNumber(args[0]) > 0:
		query = strings.ToLower(args[0])
	case len(args) == 2 && model.MonthNumber(args[0]) > 0 && isYear(args[1]):
		query = strings.ToLower(args[0]) + "-" + args[1]
	case len(args) > 0:
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /parse [month] [year] or /parse [year]")
		return
	}

	_ = h.TG.SendMessage(ctx, message.Chat.ID, fmt.Sprintf("Running parser for %s...", query))

	h.background(func(appCtx context.Context) {
		h.runParse(appCtx, message.Chat.ID, query, year)
	})
}

func (h *AdminHandlers) runParse(appCtx context.Context, chatID int64, query, year string) {
	ctx, cancel := context.WithTimeout(appCtx, parseTimeout)
	defer cancel()

	var count int
	var err error
	if year != "" {
		count, err = h.Services.Release.ParseReleasesForYear(ctx, year)
	} else {
		count, err = h.Services.Release.ParseReleasesForMonth(ctx, query)
	}
	if appCtx.Err() != nil {
		h.Logger.Info("Parser stopped by shutdown", slog.String("query", query))
		return
	}

	noticeCtx, cancelNotice := context.WithTimeout(appCtx, noticeTimeout)
	defer cancelNotice()
	switch {
	case errors.Is(err, service.ErrParseRunning):
		_ = h.TG.SendMessage(noticeCtx, chatID, "The parser is already running. Try again when it finishes")
	case err != nil:
		h.HandleError(noticeCtx, chatID, fmt.Errorf("%s: %w", query, err), "Parser error")
	default:
		_ = h.TG.SendMessage(noticeCtx, chatID, fmt.Sprintf("Parsing complete for %s. Found %d releases", query, count))
	}
}

func isYear(s string) bool {
	y, err := strconv.Atoi(s)
	return err == nil && y >= 2000 && y <= 2100
}

// Metrics shows artist and release counts.
func (h *AdminHandlers) Metrics(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		return
	}
	fCount, mCount, tCount, err := h.Services.Artist.GetCounts(ctx)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Failed to count artists")
		return
	}
	rCount, err := h.Services.Release.GetTotalReleaseCount(ctx)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Failed to count releases")
		return
	}

	text := fmt.Sprintf("<b>GemFactory Metrics:</b>\n\n"+
		"Total Artists: %d\n"+
		"Female: %d\n"+
		"Male: %d\n\n"+
		"Total Releases: %d",
		tCount, fCount, mCount, rCount)

	_ = h.TG.SendMessage(ctx, message.Chat.ID, text)
}

func (h *AdminHandlers) Export(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		return
	}

	list, err := h.Services.Artist.All(ctx)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Export error")
		return
	}

	_ = h.TG.SendMessage(ctx, message.Chat.ID, list.HTML())
}

func cutLastWord(s string) (rest, last string) {
	i := strings.LastIndexFunc(s, unicode.IsSpace)
	return s[:max(i, 0)], strings.TrimSpace(s[max(i, 0):])
}

func parseArtistList(input string) []string {
	var result []string
	for _, p := range strings.FieldsFunc(input, func(r rune) bool { return strings.ContainsRune(",/;\n", r) }) {
		if s := strings.Join(strings.Fields(p), " "); s != "" {
			result = append(result, s)
		}
	}
	return result
}
