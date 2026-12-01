package handlers

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/downloader"
)

func TestRenderStatusCard(t *testing.T) {
	state := clipTaskState{
		url:      "https://www.youtube.com/watch?v=Ta42YSMVePU",
		title:    "Candy Pink Magic Hole Flip Phone (나 어떡해)",
		hashtags: []string{"#Kpop", "#girlgroup", "#Starshiptv", "#starship", "#뮤비"},
		interval: "1:05.7 – 1:25",
		mode:     "Subtitles (ru)",
		percent:  100,
		done:     true,
	}

	got := renderStatusCard(state)
	expected := "Done https://www.youtube.com/watch?v=Ta42YSMVePU\n\n" +
		"Candy Pink Magic Hole Flip Phone (나 어떡해)\n" +
		"<pre>#Kpop #girlgroup #Starshiptv #starship #뮤비</pre>\n" +
		"<code>1:05.7 – 1:25</code> • Subtitles (ru)\n\n" +
		"<code>[████████████████]</code> 100%"

	require.Equal(t, expected, got, "renderStatusCard mismatch")
}

func TestRenderStatusCardWorking(t *testing.T) {
	state := clipTaskState{
		url:        "https://www.youtube.com/watch?v=Ta42YSMVePU",
		title:      "Candy Pink Magic Hole Flip Phone (나 어떡해)",
		hashtags:   []string{"#Kpop", "#girlgroup"},
		interval:   "1:05.7 – 1:25",
		mode:       "Subtitles (ru)",
		percent:    50,
		stage:      "download",
		statusLine: "<b>Download:</b> 50%",
		done:       false,
	}

	got := renderStatusCard(state)
	expected := "Working https://www.youtube.com/watch?v=Ta42YSMVePU\n\n" +
		"Candy Pink Magic Hole Flip Phone (나 어떡해)\n" +
		"<pre>#Kpop #girlgroup</pre>\n" +
		"<code>1:05.7 – 1:25</code> • Subtitles (ru)\n\n" +
		"<code>[████████░░░░░░░░]</code> 50%\n" +
		"<b>Download:</b> 50%"

	require.Equal(t, expected, got, "renderStatusCard working mismatch")
}

func TestFormatMode(t *testing.T) {
	require.Equal(t, "Clip", formatMode(downloader.ClipRequest{}))
	require.Equal(t, "Clip (720p)", formatMode(downloader.ClipRequest{Quality: "720p"}))
	require.Equal(t, "Clip (HQ 2K)", formatMode(downloader.ClipRequest{HQ: true}))
	require.Equal(t, "GIF", formatMode(downloader.ClipRequest{GIF: true}))
	require.Equal(t, "GIF (720p)", formatMode(downloader.ClipRequest{GIF: true, Quality: "720p"}))
	require.Equal(t, "Subtitles (ru)", formatMode(downloader.ClipRequest{SubsLang: "ru"}))
	require.Equal(t, "Subtitles (ru, 720p)", formatMode(downloader.ClipRequest{SubsLang: "ru", Quality: "720p"}))
	require.Equal(t, "Subtitles (ru, HQ)", formatMode(downloader.ClipRequest{SubsLang: "ru", HQ: true}))
	require.Equal(t, "MP3", formatMode(downloader.ClipRequest{AudioOnly: true}))
}

// Status callbacks are invoked from several goroutines; run with -race.
func TestClipCallbacksConcurrentUse(t *testing.T) {
	h := &ClipHandlers{BaseHandler: &BaseHandler{}}
	req := downloader.ClipRequest{URL: "https://youtu.be/X56FLo6qslE", Start: "0:01", End: "0:05"}
	cbs := h.newCallbacks(1, -1, false, &downloader.ParsedCommand{}, req, 0)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				cbs.OnStage(downloader.StageDownload, "")
				cbs.OnProgress(downloader.ProgressUpdate{Stage: downloader.StageDownload, Percent: j})
				cbs.OnHashtags([]string{"#a"})
				cbs.OnTranslation("p")
			}
		}(i)
	}
	wg.Wait()
}

func TestWidgetHTMLCompressedSize(t *testing.T) {
	for name, htmlDoc := range map[string]string{
		"progress.html": progressWidgetHTML,
		"clip.html":     clipWidgetHTML,
	} {
		require.NotEmpty(t, htmlDoc, name)
		require.LessOrEqual(t, len(htmlDoc), 32768, "%s uncompressed limit", name)

		var buf bytes.Buffer
		w, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
		require.NoError(t, err)
		_, err = w.Write([]byte(htmlDoc))
		require.NoError(t, err)
		require.NoError(t, w.Close())
		require.LessOrEqual(t, buf.Len(), 4096, "%s zlib compressed limit (got %d bytes)", name, buf.Len())
	}
}

func TestParseClipWidgetData(t *testing.T) {
	t.Run("valid clip with timestamps and subs", func(t *testing.T) {
		spec, err := parseClipWidgetData("c|1|ru|00:10|00:35")
		require.NoError(t, err)
		require.False(t, spec.gif)
		require.False(t, spec.audioOnly)
		require.True(t, spec.hq)
		require.Equal(t, "ru", spec.subsLang)
		require.Equal(t, []downloader.TimeInterval{{Start: "00:10", End: "00:35"}}, spec.intervals)
	})

	t.Run("valid gif and mp3 without timestamps", func(t *testing.T) {
		spec, err := parseClipWidgetData("c|0|||")
		require.NoError(t, err)
		require.False(t, spec.gif)
		require.False(t, spec.audioOnly)
		require.Equal(t, []downloader.TimeInterval{{Start: "", End: ""}}, spec.intervals)

		spec, err = parseClipWidgetData("g|0|none||")
		require.NoError(t, err)
		require.True(t, spec.gif)
		require.Empty(t, spec.subsLang)
		require.Equal(t, []downloader.TimeInterval{{Start: "", End: ""}}, spec.intervals)

		spec, err = parseClipWidgetData("a|0||1:05.5|2:10")
		require.NoError(t, err)
		require.True(t, spec.audioOnly)
		require.Equal(t, []downloader.TimeInterval{{Start: "1:05.5", End: "2:10"}}, spec.intervals)
	})

	t.Run("rejects invalid payloads", func(t *testing.T) {
		bad := []string{
			"",
			"c|0",
			"c|0||0:10|0:20|extra",
			"x|0||0:10|0:20",
			"c|2||0:10|0:20",
			"c|0|???|0:10|0:20",
			"c|0||0:10|",
			"c|0|||0:20",
			"c|0||abc|0:20",
			"c|0||0:30|0:10",
			"c|0||0:10|0:10",
			"c|0||" + strings.Repeat("0", 60) + "|1",
		}
		for _, in := range bad {
			_, err := parseClipWidgetData(in)
			require.Error(t, err, "expected error for %q", in)
		}
	})

	t.Run("progress chat data stays within 1024 bytes", func(t *testing.T) {
		raw := encodeProgressData("Error", 0, strings.Repeat("ошибка ", 300))
		require.LessOrEqual(t, len(raw), maxWidgetDataBytes)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &decoded))
		require.Equal(t, "Error", decoded["s"])
	})
}
