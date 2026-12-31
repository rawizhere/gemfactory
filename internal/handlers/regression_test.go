package handlers

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoapi"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/downloader"
	"gemfactory/internal/keyboard"
	"gemfactory/internal/model"
	"gemfactory/internal/service"
	"gemfactory/internal/settings"
	"gemfactory/internal/telegram"
)

type oneRelease struct{ model.ReleaseRepository }

func (oneRelease) GetByDateRange(_ context.Context, start, _ time.Time) ([]model.Release, error) {
	return []model.Release{{Date: start, DisplayArtist: "IVE", AlbumName: "Album"}}, nil
}

func releaseBase(t *testing.T, cfg memConfig) (*UserHandlers, *fakeAPI) {
	t.Helper()
	base, api := newTestBase(t, cfg)
	base.Keyboard = keyboard.NewManager(base.TG, base.Config)
	base.Services.Release = service.NewReleaseService(oneRelease{}, nil, nil, base.Logger)
	return NewUserHandlers(base), api
}

func TestMonthRejectsUnknownName(t *testing.T) {
	for _, text := range []string{"/month mrach", "/month 3", "/month 0 2025"} {
		h, api := releaseBase(t, memConfig{})
		h.Month(t.Context(), privateMessage(text))
		require.Len(t, api.sent(), 1, text)
		require.Contains(t, api.sent()[0], "Unknown month", text)
	}
}

func TestMonthButtonOpensTheWidget(t *testing.T) {
	h, api := releaseBase(t, memConfig{"WIDGET_RELEASES_ENABLED": "true"})
	require.NoError(t, h.HandleMonthCallback(t.Context(), &telego.CallbackQuery{
		Data:    "month_march",
		Message: &telego.Message{MessageID: 3, Date: 1, Chat: telego.Chat{ID: 1, Type: telego.ChatTypePrivate}},
	}))
	require.Equal(t, 1, api.count("sendWidget"))
	require.Zero(t, api.count("sendMessage"))
}

func TestCommandWithOnlyALinkOpensTheClipWidget(t *testing.T) {
	base, api := newTestBase(t, memConfig{"WIDGET_CLIP_ENABLED": "true"})
	NewClipHandlers(base, nil, nil).Clip(t.Context(), privateMessage("/clip "+testVideo))
	require.Equal(t, 1, api.count("sendWidget"))
	require.Zero(t, api.count("sendMessage"))
}

func TestGrokLimitDefaultMatchesThePanel(t *testing.T) {
	base, _ := newTestBase(t, memConfig{"GROK_ENABLED": "true"})
	t.Setenv("GROK_RATE_LIMIT", "")
	calls := 0
	base.Spawn = func(func(context.Context)) bool { calls++; return true }
	h := NewGrokHandlers(base)
	m := privateMessage("@grok")
	m.From = &telego.User{ID: 3, Username: "guest"}
	m.ReplyToMessage = &telego.Message{MessageID: 3, Text: "claim"}
	want, err := strconv.Atoi(settings.GrokRateLimit.Def)
	require.NoError(t, err)
	for range want + 2 {
		h.Run(t.Context(), m, GrokFactCheck, "")
	}
	require.Equal(t, want, calls)
}

type stuckArtists struct {
	model.ArtistRepository
	entered, release chan struct{}
}

func (s stuckArtists) GetActive(context.Context) ([]model.Artist, error) {
	close(s.entered)
	<-s.release
	return nil, context.Canceled
}

func TestBusyParserIsReported(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	artists := stuckArtists{entered: make(chan struct{}), release: make(chan struct{})}
	releases := service.NewReleaseService(oneRelease{}, artists, nil, base.Logger)
	base.Services.Release = releases
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = releases.ParseReleasesForMonth(context.Background(), "march-2025")
	}()
	<-artists.entered
	NewAdminHandlers(base).runParse(t.Context(), 1, "march-2025", "")
	close(artists.release)
	<-done
	require.Equal(t, []string{"The parser is already running. Try again when it finishes"}, api.sent())
}

// Job callbacks come from the worker and from a resubmitting goroutine; run with -race.
func TestCardSurvivesConcurrentUpdates(t *testing.T) {
	base, _ := newTestBase(t, memConfig{})
	card := audioCard(NewClipHandlers(base, nil, nil), 7)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 20 {
				card.Update(downloader.JobState{Stage: downloader.StageDownload, Progress: downloader.ProgressUpdate{Percent: i*20 + j}})
			}
			card.Fail("boom")
		})
	}
	wg.Wait()
}

type deadlineCaller struct {
	mu   sync.Mutex
	left map[string]time.Duration
}

func (c *deadlineCaller) Call(ctx context.Context, url string, _ *telegoapi.RequestData) (*telegoapi.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := ctx.Deadline(); ok {
		c.left[url[strings.LastIndexByte(url, '/')+1:]] = time.Until(d)
	}
	return &telegoapi.Response{Ok: true, Result: []byte(`{"message_id":7}`)}, nil
}

func TestUploadIsBoundedByADeadline(t *testing.T) {
	base, _ := newTestBase(t, memConfig{})
	caller := &deadlineCaller{left: map[string]time.Duration{}}
	tg, err := telegram.NewClient("123456789:"+strings.Repeat("a", 35), base.Logger, telego.WithAPICaller(caller))
	require.NoError(t, err)
	base.TG = tg
	audioCard(NewClipHandlers(base, nil, nil), 7).Done(finishedClip(t))
	require.InDelta(t, uploadTimeout, caller.left["sendAudio"], float64(time.Minute))
}

func TestDirectDownloadsHaveNoModeLabel(t *testing.T) {
	require.Empty(t, formatMode(downloader.ClipRequest{Shorts: true}))
}

func TestWidgetsStayAccessible(t *testing.T) {
	empty, err := renderReleasesWidget(releasesWidgetData{Title: "T"})
	require.NoError(t, err)
	require.Contains(t, empty, `<div id="e">No releases</div>`)
	require.Contains(t, empty, `aria-label="Filter releases"`)
	for _, want := range []string{`role="group" aria-label="Output format"`, `aria-pressed="true"`, `role="alert"`, "sbEl.disabled=isAudio", ":focus-visible"} {
		require.Contains(t, clipWidgetHTML, want)
	}
	require.Contains(t, progressWidgetHTML, `<progress id="f" class="bar" max="100" value="0" aria-labelledby="s"`)
}

func TestCardAndWidgetReplyToTheRequest(t *testing.T) {
	for _, cfg := range []memConfig{{"WIDGET_PROGRESS_ENABLED": "true"}, {"WIDGET_PROGRESS_ENABLED": "false"}} {
		base, api := newTestBase(t, cfg)
		h := NewClipHandlers(base, nil, nil)
		h.newCard(t.Context(), 1, downloader.ClipRequest{URL: testVideo}, 5)
		require.True(t, h.sendClipWidget(t.Context(), 1, downloader.ClipRequest{URL: testVideo}, 6))
		require.Contains(t, api.bodies[0], `"reply_parameters":{"message_id":5,"allow_sending_without_reply":true}`)
		require.Contains(t, api.bodies[1], `"reply_parameters":{"message_id":6,"allow_sending_without_reply":true}`)
	}
}
