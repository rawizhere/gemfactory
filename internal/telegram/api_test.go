package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mymmrac/telego"
	"github.com/stretchr/testify/require"
)

var testToken = "123456789:" + strings.Repeat("a", 35)

type apiCall struct {
	at     time.Time
	method string
	body   map[string]any
}

// testClient talks to a fake Bot API; reply returns the response for the n-th call, "" meaning success.
func testClient(t *testing.T, logger *slog.Logger, reply func(n int) string) (*Client, func() []apiCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []apiCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c := apiCall{at: time.Now(), method: r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]}
		_ = json.Unmarshal(raw, &c.body)
		mu.Lock()
		calls = append(calls, c)
		n := len(calls)
		mu.Unlock()
		out := ""
		if reply != nil {
			out = reply(n)
		}
		if out == "" {
			out = `{"ok":true,"result":{"message_id":7,"date":1,"chat":{"id":1,"type":"private"}}}`
		}
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	c, err := NewClient(testToken, logger, telego.WithAPIServer(srv.URL))
	require.NoError(t, err)
	return c, func() []apiCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]apiCall(nil), calls...)
	}
}

func TestLongMessageArrivesInPacedOrderedChunks(t *testing.T) {
	c, calls := testClient(t, nil, nil)
	text := strings.Repeat("a", 3000) + "\n" + strings.Repeat("b", 3000)
	markup := &telego.InlineKeyboardMarkup{InlineKeyboard: [][]telego.InlineKeyboardButton{{{Text: "x", CallbackData: "x"}}}}
	require.NoError(t, c.SendMessageWithMarkup(t.Context(), 1, text, markup))
	got := calls()
	require.Len(t, got, 2)
	require.Equal(t, strings.Repeat("a", 3000), got[0].body["text"])
	require.Equal(t, strings.Repeat("b", 3000), got[1].body["text"])
	require.GreaterOrEqual(t, got[1].at.Sub(got[0].at), 300*time.Millisecond)
	require.Nil(t, got[0].body["reply_markup"])
	require.NotNil(t, got[1].body["reply_markup"])
}

func TestTokenNeverReachesTheLogs(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c, _ := testClient(t, logger, func(int) string { return `{"ok":false,"error_code":400,"description":"bad"}` })
	require.Error(t, c.SendMessage(t.Context(), 1, "hi"))
	require.Contains(t, logs.String(), "[REDACTED_TOKEN]")
	require.NotContains(t, logs.String(), testToken)
}

func TestRateLimitedCallIsRetriedAfterTheDelay(t *testing.T) {
	c, calls := testClient(t, nil, func(n int) string {
		if n == 1 {
			return `{"ok":false,"error_code":429,"description":"slow down","parameters":{"retry_after":1}}`
		}
		return ""
	})
	require.NoError(t, c.SendMessage(t.Context(), 1, "hi"))
	got := calls()
	require.Len(t, got, 2)
	require.GreaterOrEqual(t, got[1].at.Sub(got[0].at), time.Second)
}

func TestCallbackAnswerIsTrackedOnlyWhenAccepted(t *testing.T) {
	c, _ := testClient(t, nil, func(n int) string {
		if n == 1 {
			return `{"ok":false,"error_code":400,"description":"too old"}`
		}
		return `{"ok":true,"result":true}`
	})
	ctx, answered := TrackCallbackAnswer(t.Context())
	require.Error(t, c.AnswerCallbackQuery(ctx, "1", "a", false))
	require.False(t, answered.Load())
	require.NoError(t, c.AnswerCallbackQuery(ctx, "1", "a", false))
	require.True(t, answered.Load())
}

func TestUnchangedEditIsNotAnError(t *testing.T) {
	c, _ := testClient(t, nil, func(int) string {
		return `{"ok":false,"error_code":400,"description":"Bad Request: message is not modified"}`
	})
	require.NoError(t, c.EditMessageText(t.Context(), 1, 2, "same"))
}

func TestSlowProgressNeverBlocksTheUpload(t *testing.T) {
	release := make(chan struct{})
	var last int
	report, stop := asyncProgress(func(pct int, _, _ string) { <-release; last = pct })
	done := make(chan struct{})
	go func() {
		for i := range 100 {
			report(i+1, "", "")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a slow status edit blocked the file reader")
	}
	close(release)
	stop()
	require.Equal(t, 100, last, "the newest progress wins")
}

func TestThumbnailLeavesNeighboursAlone(t *testing.T) {
	dir := t.TempDir()
	video, neighbour := filepath.Join(dir, "v.mp4"), filepath.Join(dir, "v_thumb.jpg")
	require.NoError(t, os.WriteFile(neighbour, []byte("post photo"), 0o600))
	ffmpeg := filepath.Join(dir, "ffmpeg")
	require.NoError(t, os.WriteFile(ffmpeg, []byte("#!/bin/sh\nfor out; do :; done\necho jpg > \"$out\"\n"), 0o700))
	t.Setenv("FFMPEG_BINARY", ffmpeg)

	thumb := generateVideoThumbnail(t.Context(), video)
	require.NotEmpty(t, thumb)
	require.NotEqual(t, neighbour, thumb)
	got, err := os.ReadFile(neighbour)
	require.NoError(t, err)
	require.Equal(t, "post photo", string(got))

	require.NoError(t, os.Remove(thumb))
	require.NoError(t, os.WriteFile(ffmpeg, []byte("#!/bin/sh\nexit 1\n"), 0o700))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	require.Empty(t, generateVideoThumbnail(ctx, video))
	left, err := filepath.Glob(filepath.Join(dir, "thumb-*"))
	require.NoError(t, err)
	require.Empty(t, left)
}

var (
	tagRe    = regexp.MustCompile(`<[^<>]*>`)
	entityRe = regexp.MustCompile(`&(amp|lt|gt|#34|#39);`)
)

// checkChunks asserts that every chunk is valid Telegram HTML and that no visible text is lost.
func checkChunks(t *testing.T, text string, chunks []string) {
	t.Helper()
	visible := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, tagRe.ReplaceAllString(s, ""))
	}
	var joined strings.Builder
	for _, chunk := range chunks {
		require.True(t, utf8.ValidString(chunk), "%q", chunk)
		rest := entityRe.ReplaceAllString(tagRe.ReplaceAllString(chunk, ""), "")
		require.NotContains(t, rest, "&", "broken entity in %q", chunk)
		require.NotContains(t, rest, "<", "broken tag in %q", chunk)
		require.NotContains(t, rest, ">", "broken tag in %q", chunk)
		require.Equal(t, strings.Count(chunk, "</"), strings.Count(chunk, "<")-strings.Count(chunk, "</"), "unbalanced %q", chunk)
		joined.WriteString(chunk)
	}
	require.Equal(t, visible(text), visible(joined.String()))
}

func FuzzSplitMessage(f *testing.F) {
	f.Add("Girls' Generation, AT&T, <3; "+strings.Repeat("x", 40), uint8(0))
	f.Add("line one\nline two\n\n"+strings.Repeat("ы", 100), uint8(7))
	f.Add(strings.Repeat("'", 50), uint8(3))
	f.Fuzz(func(t *testing.T, s string, n uint8) {
		if !utf8.ValidString(s) {
			t.Skip()
		}
		limit := 40 + int(n)
		text := "<b>head</b>\n<code>" + html.EscapeString(s) + "</code> <a href=\"u v\">YT</a>"
		checkChunks(t, text, splitMessage(text, limit))
	})
}

func TestSplitKeepsRunesWholeInsideAnOversizedTag(t *testing.T) {
	for _, chunk := range splitMessage("<a href=\""+strings.Repeat("ы", 60)+"\">x</a>", 40) {
		require.True(t, utf8.ValidString(chunk), "%q", chunk)
	}
}

func TestSplitKeepsTagAttributesAcrossChunks(t *testing.T) {
	chunks := splitMessage("<a href=\"https://e.com/x\">one\ntwo\nthree</a>", 34)
	require.Greater(t, len(chunks), 1)
	for _, chunk := range chunks {
		require.True(t, strings.HasPrefix(chunk, "<a href=\"https://e.com/x\">"), chunk)
		require.True(t, strings.HasSuffix(chunk, "</a>"), chunk)
	}
}

func TestUploadReportsProgressUpToTheWholeFile(t *testing.T) {
	c, calls := testClient(t, nil, nil)
	file := filepath.Join(t.TempDir(), "a.mp3")
	require.NoError(t, os.WriteFile(file, bytes.Repeat([]byte("x"), 2048), 0o600))
	var pct int
	var size string
	require.NoError(t, c.SendAudioFile(t.Context(), 1, file, "cap", func(p int, _, s string) { pct, size = p, s }, 5))
	require.Equal(t, 100, pct)
	require.Equal(t, "2.0 KB / 2.0 KB", size)
	require.Equal(t, "sendAudio", calls()[0].method)
}
