package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mymmrac/telego"

	"gemfactory/internal/model"
	"gemfactory/internal/service"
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

	parts := strings.Fields(message.Text)
	if len(parts) < 3 {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /add_artist <names> [-f|-m]")
		return
	}

	args := parts[1:]
	flag := args[len(args)-1]
	isFemale := flag == "-f"
	if flag != "-f" && flag != "-m" {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Please specify gender flag: -f or -m")
		return
	}

	artistNamesStr := strings.Join(args[:len(args)-1], " ")
	artistNames := h.parseArtistList(artistNamesStr)

	count, err := h.Services.Artist.Add(ctx, artistNames, isFemale)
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

	parts := strings.Fields(message.Text)
	if len(parts) < 2 {
		_ = h.TG.SendMessage(ctx, message.Chat.ID, "Usage: /remove_artist <names>")
		return
	}

	artistNamesStr := strings.Join(parts[1:], " ")
	artistNames := h.parseArtistList(artistNamesStr)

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
	now := time.Now()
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

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		var count int
		var err error
		if year != "" {
			count, err = h.Services.Release.ParseReleasesForYear(bgCtx, year)
		} else {
			count, err = h.Services.Release.ParseReleasesForMonth(bgCtx, query)
		}
		if errors.Is(err, service.ErrParseRunning) {
			_ = h.TG.SendMessage(bgCtx, message.Chat.ID, "The parser is already running. Try again when it finishes")
			return
		}
		if err != nil {
			h.HandleError(context.WithoutCancel(bgCtx), message.Chat.ID, fmt.Errorf("%s: %w", query, err), "Parser error")
			return
		}
		_ = h.TG.SendMessage(bgCtx, message.Chat.ID, fmt.Sprintf("Parsing complete for %s. Found %d releases", query, count))
	}()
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

func (h *AdminHandlers) Export(ctx context.Context, message *telego.Message) {
	if !h.IsAdmin(ctx, message.From) {
		return
	}

	response, err := h.Services.Artist.Export(ctx)
	if err != nil {
		h.HandleError(ctx, message.Chat.ID, err, "Export error")
		return
	}

	_ = h.TG.SendMessage(ctx, message.Chat.ID, response)
}

func (h *AdminHandlers) parseArtistList(input string) []string {
	r := strings.NewReplacer("/", ",", ";", ",", "\n", ",")
	parts := strings.Split(r.Replace(input), ",")
	var result []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			result = append(result, s)
		}
	}
	return result
}
