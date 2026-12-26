package handlers

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/downloader"
)

const testVideo = "https://youtu.be/X56FLo6qslE"

func pendingWidget(t *testing.T, req downloader.ClipRequest) *ClipHandlers {
	t.Helper()
	base, _ := newTestBase(t, memConfig{})
	h := NewClipHandlers(base, nil, nil)
	require.True(t, h.sendClipWidget(t.Context(), 1, req, 5))
	return h
}

func TestDoubleSubmitClaimsTheWidgetOnce(t *testing.T) {
	h := pendingWidget(t, downloader.ClipRequest{URL: testVideo})
	var claimed atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, _, err := h.claimWidget(1, 7, "c|0||0:10|0:20"); err == nil {
				claimed.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, claimed.Load())
}

func TestRefusedSubmissionKeepsTheWidget(t *testing.T) {
	h := pendingWidget(t, downloader.ClipRequest{URL: testVideo})
	for _, data := range []string{"c|0|||", "c|0||0:20|0:10", "c|0||0:10|NaN", "junk"} {
		_, _, err := h.claimWidget(1, 7, data)
		require.Error(t, err, data)
		require.NotErrorIs(t, err, errWidgetExpired, data)
	}
	req, replyTo, err := h.claimWidget(1, 7, "g|1||0:10|0:20")
	require.NoError(t, err)
	require.Equal(t, 5, replyTo)
	require.Equal(t, downloader.ClipRequest{URL: testVideo, GIF: true, HQ: true, Start: "0:10", End: "0:20"}, req)

	_, _, err = h.claimWidget(1, 7, "c|0||0:10|0:20")
	require.ErrorIs(t, err, errWidgetExpired)
}

func TestWidgetKeepsTheDirectLinkOptions(t *testing.T) {
	const post = "https://x.com/u/status/42"
	h := pendingWidget(t, downloader.DirectRequest(post, post+" nodesc"))

	_, _, err := h.claimWidget(1, 7, "g|0|||")
	require.ErrorIs(t, err, errNeedTimes, "a whole post cannot become a GIF")

	req, _, err := h.claimWidget(1, 7, "c|0|||")
	require.NoError(t, err)
	require.Equal(t, downloader.ClipRequest{URL: post, Shorts: true, NoDesc: true}, req)
}

func TestWidgetOpensInTheModeOfTheCommand(t *testing.T) {
	for mode, want := range map[downloader.Mode]string{
		downloader.ModeClip:  "",
		downloader.ModeGIF:   "[data-m=g]",
		downloader.ModeAudio: "[data-m=a]",
		downloader.ModeSubs:  "getElementById('sb').value='en'",
	} {
		script := presetScript(widgetPreset(testVideo, mode))
		require.Contains(t, script, want)
		require.Equal(t, want == "", script == "")
	}
	require.Contains(t, presetScript(downloader.ClipRequest{HQ: true}), "getElementById('hq').checked=true")
	require.Empty(t, presetScript(downloader.ClipRequest{SubsLang: "';alert(1)//"}))

	for _, hook := range []string{`data-m="g"`, `data-m="a"`, `id="hq"`, `id="sb"`, "</body>"} {
		require.Contains(t, clipWidgetHTML, hook, "the preset script relies on it")
	}
	worst := strings.Replace(clipWidgetHTML, "</body>", presetScript(downloader.ClipRequest{GIF: true, HQ: true, SubsLang: "en"})+"</body>", 1)
	require.LessOrEqual(t, zlibCompressedLen([]byte(worst)), widgetMaxZlibBytes)
}

func finishedClip(t *testing.T) downloader.Result {
	t.Helper()
	file := filepath.Join(t.TempDir(), "clip.mp3")
	require.NoError(t, os.WriteFile(file, []byte("audio"), 0o644))
	return downloader.Result{Media: []downloader.PostMedia{{Path: file}}}
}

func audioCard(h *ClipHandlers, statusID int) *clipCard {
	return &clipCard{h: h, chatID: 1, replyTo: 5, statusID: statusID,
		view: cardView{req: downloader.ClipRequest{URL: testVideo, AudioOnly: true, Shorts: true}}}
}

func TestFailedUploadKeepsTheCardWithTheError(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	api.fail("sendAudio")
	card := audioCard(NewClipHandlers(base, nil, nil), 7)
	card.Done(finishedClip(t))

	require.False(t, card.view.done)
	require.False(t, api.called("deleteMessage"))
	texts := api.sent()
	require.Contains(t, texts[len(texts)-1], "Failed to send file")
}

func TestFailFallsBackToAMessage(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	h := NewClipHandlers(base, nil, nil)
	audioCard(h, -1).Fail("no card")
	require.Equal(t, 1, api.count("sendMessage"))

	api.fail("editMessageText")
	audioCard(h, 7).Fail("card is gone")
	require.Equal(t, 2, api.count("sendMessage"))
}

func TestFailedEditIsRetriedWithTheSameText(t *testing.T) {
	base, api := newTestBase(t, memConfig{})
	card := audioCard(NewClipHandlers(base, nil, nil), 7)
	api.fail("editMessageText")
	state := downloader.JobState{Title: "Song"}
	card.Update(state)
	require.Empty(t, card.lastRender)

	api.mu.Lock()
	api.failing = nil
	api.mu.Unlock()
	card.Update(state)
	card.Update(state)
	require.Equal(t, 2, api.count("editMessageText"))
}
