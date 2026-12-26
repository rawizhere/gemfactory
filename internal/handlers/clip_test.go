package handlers

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/downloader"
)

var cardFixture = cardView{
	req: downloader.ClipRequest{URL: "https://www.youtube.com/watch?v=Ta42YSMVePU", Start: "1:05.7", End: "1:25", SubsLang: "ru"},
	state: downloader.JobState{
		Title:    "Candy Pink Magic Hole Flip Phone (나 어떡해)",
		Hashtags: []string{"#Kpop", "#girlgroup"},
	},
}

func TestRenderStatusCard(t *testing.T) {
	const head = " https://www.youtube.com/watch?v=Ta42YSMVePU\n\n" +
		"Candy Pink Magic Hole Flip Phone (나 어떡해)\n" +
		"<pre>#Kpop #girlgroup</pre>\n" +
		"<code>1:05.7 – 1:25</code> • Subtitles (ru)\n\n"

	v := cardFixture
	v.state.Stage = downloader.StageDownload
	v.state.Progress = downloader.ProgressUpdate{Percent: 50}
	require.Equal(t, "Working"+head+"<code>[████████░░░░░░░░]</code> 50%\n<b>Download:</b> 50%", renderStatusCard(v))

	v.done = true
	require.Equal(t, "Done"+head+"<code>[████████████████]</code> 100%", renderStatusCard(v))
}

func TestStatusLine(t *testing.T) {
	progress := downloader.ProgressUpdate{Percent: 10, Speed: "2x", Size: "5 MB"}
	cases := []struct {
		req   downloader.ClipRequest
		state downloader.JobState
		want  string
	}{
		{downloader.ClipRequest{URL: "u"}, downloader.JobState{}, "Processing u..."},
		{downloader.ClipRequest{}, downloader.JobState{Stage: downloader.StageQueued}, "Waiting for a free slot..."},
		{downloader.ClipRequest{}, downloader.JobState{Stage: downloader.StageTranslate, Detail: "ru → <x>"}, "<b>Translating:</b> ru → &lt;x&gt;..."},
		{downloader.ClipRequest{AudioOnly: true}, downloader.JobState{Stage: downloader.StageDownload}, "<b>Download:</b> Downloading audio..."},
		{downloader.ClipRequest{}, downloader.JobState{Stage: downloader.StageDownload, Progress: progress}, "<b>Download:</b> 5 MB (2x)"},
		{downloader.ClipRequest{SubsLang: "ru"}, downloader.JobState{Stage: downloader.StageReencode, Progress: progress}, "<b>Re-encoding:</b> Burning subtitles (ru • 2x)"},
		{downloader.ClipRequest{}, downloader.JobState{Stage: downloader.StageUpload}, "<b>Upload:</b> Uploading to Telegram..."},
		{downloader.ClipRequest{}, downloader.JobState{Stage: downloader.StageUpload, Progress: progress}, "<b>Upload:</b> 5 MB (2x)"},
	}
	for _, c := range cases {
		require.Equal(t, c.want, statusLine(cardView{req: c.req, state: c.state}))
	}
}

func TestProgressChatData(t *testing.T) {
	v := cardFixture
	require.JSONEq(t, `{"s":"Preparing","p":0,"d":"Initializing..."}`, progressChatData(v))
	v.state.Stage, v.state.Detail = downloader.StageTranslate, "ru"
	require.JSONEq(t, `{"s":"Translating","p":0,"d":"ru..."}`, progressChatData(v))
}

func TestWidgetRequest(t *testing.T) {
	_, err := parseClipWidgetData("c|0|||0:20")
	require.ErrorIs(t, err, errNeedTimes)
	_, err = parseClipWidgetData("c|0||0:10|")
	require.ErrorIs(t, err, errNeedTimes)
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
	t.Run("accepts valid payloads", func(t *testing.T) {
		for in, want := range map[string]downloader.ClipRequest{
			"c|1|ru|00:10|00:35": {HQ: true, SubsLang: "ru", Start: "00:10", End: "00:35"},
			"c|0|||":             {},
			"g|0|none||":         {GIF: true},
			"a|0|ru|1:05.5|2:10": {AudioOnly: true, Start: "1:05.5", End: "2:10"},
		} {
			req, err := parseClipWidgetData(in)
			require.NoError(t, err, in)
			require.Equal(t, want, req, in)
		}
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
			"c|0||0:10|NaN",
			"c|0||0:10|Inf",
			"c|0||1e1|1e2",
			"a|0||0x1|0x2",
			"c|0||-5|0:20",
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
