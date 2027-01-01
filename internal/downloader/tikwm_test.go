package downloader

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/translate"
)

const probedOriginal = `echo '{"streams":[{"codec_type":"video","codec_name":"hevc","width":1080,"height":1920,"duration":"19.3"},{"codec_type":"audio","codec_name":"aac"}]}'`

const encodes = `echo x > "$out"`

func tikwmReady(link string) func(string) (int, string) {
	return func(path string) (int, string) {
		if strings.HasSuffix(path, "/submit") {
			return 200, `{"code":0,"data":{"task_id":"1"}}`
		}
		if strings.HasSuffix(path, "/result") {
			return 200, `{"code":0,"data":{"status":2,"detail":{"play_url":"` + link + `"}}}`
		}
		return 200, "video"
	}
}

func tiktokJob(t *testing.T, quality, ffmpeg, probe string, api func(path string) (int, string)) (f *fakeYTDLP, sent *string) {
	t.Helper()
	fakeFFmpeg(t, ffmpeg, probe)
	f, sent = &fakeYTDLP{}, new(string)
	s := newFakeService(t, f)
	s.ytdlp.run = metaRunner(f, map[string]any{"id": "7", "title": "T", "duration": 19,
		"webpage_url": "https://www.tiktok.com/@u/video/7?_r=1&_t=sharer"})
	stubHTTP(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			*sent = string(body)
		}
		return api(r.URL.Path)
	})
	w := newRecorder()
	req := DirectRequest("https://vm.tiktok.com/abc/", "")
	req.Quality = quality
	require.NoError(t, s.Submit(t.Context(), req, w))
	require.Len(t, w.wait(t).Media, 1)
	return f, sent
}

func TestTikTokOriginalComesFirst(t *testing.T) {
	polls, ready := 0, tikwmReady("https://cdn.example/o.mp4")
	f, sent := tiktokJob(t, "", encodes, probedOriginal, func(path string) (int, string) {
		if strings.HasSuffix(path, "/result") {
			if polls++; polls == 1 {
				return 200, `{"code":0,"data":{"status":1,"detail":{}}}`
			}
		}
		return ready(path)
	})
	require.Nil(t, f.call("--video-multistreams"), "yt-dlp must not download when the original is there")
	require.Equal(t, 2, polls)
	require.Equal(t, "url=https%3A%2F%2Fwww.tiktok.com%2F%40u%2Fvideo%2F7&web=1", *sent, "the sharer's ID must not leak")
}

func TestTikTokFallsBackToYTDLP(t *testing.T) {
	ready := tikwmReady
	const file = "https://cdn.example/o.mp4"
	for name, tc := range map[string]struct {
		ffmpeg, probe string
		api           func(string) (int, string)
	}{
		"service down": {encodes, probedOriginal, func(string) (int, string) { return 503, "" }},
		"quota":        {encodes, probedOriginal, func(string) (int, string) { return 200, `{"code":-1,"msg":"limit"}` }},
		"no file":      {encodes, probedOriginal, ready("")},
		"not https":    {encodes, probedOriginal, ready("http://10.0.0.1/o.mp4")},
		"cut short":    {encodes, strings.Replace(probedOriginal, "19.3", "9.3", 1), ready(file)},
		"no sound":     {encodes, strings.Replace(probedOriginal, `"audio"`, `"data"`, 1), ready(file)},
		"encode fails": {`case "$*" in *_original.mp4*) exit 1;; esac; ` + encodes, probedOriginal, ready(file)},
		"not a video":  {encodes, "exit 1", ready(file)},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := tiktokJob(t, "", tc.ffmpeg, tc.probe, tc.api)
			require.Equal(t, "res,vcodec:h264", valueAfter(f.call("--video-multistreams"), "-S"))
		})
	}
}

func TestTikTokBelowFullHDSkipsOriginal(t *testing.T) {
	f, sent := tiktokJob(t, "720p", encodes, probedOriginal, tikwmReady("https://cdn.example/o.mp4"))
	require.Empty(t, *sent)
	require.Equal(t, "res:720,vcodec:h264", valueAfter(f.call("--video-multistreams"), "-S"))
}

func TestTikTokFailedReencodeDropsSecondVideo(t *testing.T) {
	copied := filepath.Join(t.TempDir(), "copied")
	tiktokJob(t, "", `case "$*" in *"-c copy"*_main.mp4*) touch "`+copied+`";; *) exit 1;; esac; `+encodes, probedOriginal,
		func(string) (int, string) { return 503, "" })
	require.FileExists(t, copied)
}

func TestTikTokAudioKeepsItsCache(t *testing.T) {
	hash := func(url string, audio bool) string {
		return settingsHash(EncodeOptions{}, translate.Config{}, ClipRequest{URL: url, AudioOnly: audio})
	}
	const tiktok, other = "https://www.tiktok.com/@u/video/7", "https://youtu.be/x"
	require.Equal(t, hash(other, true), hash(tiktok, true))
	require.NotEqual(t, hash(other, false), hash(tiktok, false))
}
