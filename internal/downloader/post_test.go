package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/translate"
)

func TestFindTweet(t *testing.T) {
	raw := []byte(`{"data": {"entries": [{"tweet_results": {"result": {"__typename": "TweetWithVisibilityResults", "tweet": {
		"rest_id": "42",
		"quoted_status_result": {"result": {"rest_id": "41", "legacy": {"full_text": "quoted"}}},
		"legacy": {
			"full_text": "Q&amp;A #tag see https://t.co/link https://t.co/media",
			"entities": {"urls": [{"url": "https://t.co/link", "expanded_url": "https://example.com"}]},
			"extended_entities": {"media": [
				{"type": "photo", "url": "https://t.co/media", "media_url_https": "https://pbs.twimg.com/media/A.jpg"},
				{"type": "video", "url": "https://t.co/media", "video_info": {"duration_millis": 10000, "variants": [
					{"content_type": "application/x-mpegURL", "url": "https://v/pl.m3u8"},
					{"content_type": "video/mp4", "bitrate": 832000, "url": "https://v/540.mp4"},
					{"content_type": "video/mp4", "bitrate": 8768000, "url": "https://v/1080.mp4"}
				]}}
			]}
		}
	}}}}]}}`)

	tw := findTweet(raw, "42")
	require.NotNil(t, tw)
	src := tw.source(49 << 20)
	require.Equal(t, "Q&A #tag see https://example.com", src.text)
	require.Equal(t, []postItem{
		{url: "https://pbs.twimg.com/media/A.jpg?name=orig"},
		{video: true, url: "https://v/1080.mp4"},
	}, src.items)

	// 10s at 8.7 Mbit/s is ~11 MB: a 5 MB budget must fall back to the 540p variant.
	require.Equal(t, "https://v/540.mp4", tw.source(5 << 20).items[1].url)

	require.Equal(t, "quoted", findTweet(raw, "41").source(1).text)
	require.Nil(t, findTweet(raw, "43"))
	require.Nil(t, findTweet([]byte("<html>"), "42"))
}

func TestTextHashtags(t *testing.T) {
	require.Equal(t, []string{"KiiiKiii", "키키", "LEESOL"},
		textHashtags("Sunset\n\n#KiiiKiii #키키\n#LEESOL #leesol"))
}

func TestPostManifestRoundTripAndExpiry(t *testing.T) {
	dir := t.TempDir()
	photo := filepath.Join(dir, "ig_x_1.jpg")
	video := filepath.Join(dir, "ig_x_2.mp4")
	require.NoError(t, os.WriteFile(photo, []byte("p"), 0644))
	require.NoError(t, os.WriteFile(video, []byte("v"), 0644))
	manifest := filepath.Join(dir, "ig_x_post.json")

	newPostManifest("Sunset", []string{"#a"}, "<b>Sunset</b>", []PostMedia{{Path: photo}, {Path: video, Video: true}}).save(manifest)
	m, media := readPostManifest(manifest)
	require.NotNil(t, m)
	require.Equal(t, "<b>Sunset</b>", m.Caption)
	require.Equal(t, []PostMedia{{Path: photo}, {Path: video, Video: true}}, media)

	// One expired item invalidates the whole cached post.
	require.NoError(t, os.Remove(video))
	m, _ = readPostManifest(manifest)
	require.Nil(t, m)
}

func TestIsPostJob(t *testing.T) {
	url := "https://x.com/u/status/1"
	require.True(t, isPostJob(ClipRequest{URL: url, Shorts: true}))
	require.False(t, isPostJob(ClipRequest{URL: url, AudioOnly: true}), "/mp3 keeps the yt-dlp path")
	require.False(t, isPostJob(ClipRequest{URL: url, Start: "0:01", End: "0:05"}), "intervals keep the yt-dlp path")
	require.False(t, isPostJob(ClipRequest{URL: "https://vm.tiktok.com/x"}))
}

func TestResubmitDonePostDeliversWholeAlbum(t *testing.T) {
	s := newTestService(t)
	req := ClipRequest{URL: "https://www.instagram.com/p/ABC123/", Shorts: true}

	dir := s.workbenchDir("ig_ABC123")
	var media []PostMedia
	for _, name := range []string{"ig_ABC123_1.jpg", "ig_ABC123_2.jpg"} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
		media = append(media, PostMedia{Path: p})
	}
	newPostManifest("title", nil, "caption", media).save(filepath.Join(dir, "ig_ABC123_post.json"))

	s.jobs["ig_ABC123_full"] = &Job{ID: "ig_ABC123_full", VideoID: "ig_ABC123", Request: req, Status: StatusDone, OutputDir: media[0].Path}

	got := make(chan []PostMedia, 1)
	_, err := s.SubmitWithCallbacks(context.Background(), req, &ClipCallbacks{
		OnPostDone: func(m []PostMedia, _ string) { got <- m },
		OnDone:     func(string, string) { t.Error("OnDone must not be used for posts") },
	})
	require.NoError(t, err)
	select {
	case m := <-got:
		require.Equal(t, media, m)
	case <-time.After(5 * time.Second):
		t.Fatal("album was not delivered")
	}
}

// Resubmitting a running job while the worker reads its callbacks must be race-free (run with -race).
func TestJobAccessIsRaceFree(t *testing.T) {
	s := newTestService(t)
	req := ClipRequest{URL: "https://www.instagram.com/p/RACE1/", Shorts: true}

	dir := s.workbenchDir("ig_RACE1")
	p := filepath.Join(dir, "ig_RACE1_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	newPostManifest("title", []string{"#tag"}, "caption", []PostMedia{{Path: p}}).save(filepath.Join(dir, "ig_RACE1_post.json"))

	done := make(chan struct{}, 2)
	cbs := func() *ClipCallbacks {
		return &ClipCallbacks{
			OnStage:    func(string, string) {},
			OnHashtags: func([]string) {},
			OnPostDone: func([]PostMedia, string) { done <- struct{}{} },
		}
	}
	job, err := s.SubmitWithCallbacks(context.Background(), req, cbs())
	require.NoError(t, err)
	_, err = s.SubmitWithCallbacks(context.Background(), req, cbs())
	require.NoError(t, err)
	_, _ = json.Marshal(job)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("post was not delivered")
	}
	waitForJobs(t, s)
}

func waitForJobs(t *testing.T, s *Service) {
	t.Helper()
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, job := range s.jobs {
			if job.Status.Active() {
				return false
			}
		}
		return true
	}, 5*time.Second, time.Millisecond)
}

func TestFormatPostCaption(t *testing.T) {
	require.Empty(t, formatPostCaption(" "))
	require.Equal(t, "<b>one &amp; only</b>", formatPostCaption("one & only"))
	require.Equal(t, "<b>first</b>\n\nsecond &lt;3\n#tag", formatPostCaption("first\n\nsecond <3\n#tag"))

	exact := strings.Repeat("a", telegramCaptionLimitUTF16)
	require.Equal(t, "<b>"+exact+"</b>", formatPostCaption(exact))

	cut := strings.TrimSuffix(strings.TrimPrefix(formatPostCaption(strings.Repeat("🫧", 600)), "<b>"), "</b>")
	require.Equal(t, strings.Repeat("🫧", 511)+"…", cut)
}

func stubYTDLPTweet(t *testing.T, response string) (fetches func() int) {
	t.Helper()
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "response.json"), []byte(response), 0644))
	script := "#!/bin/sh\necho call >> '" + calls + "'\ncp '" + filepath.Join(bin, "response.json") + "' ./tweet.dump\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "yt-dlp"), []byte(script), 0755))
	setYTDLPBinary := func(path string, ready bool) (oldPath string, oldReady bool) {
		resolveMu.Lock()
		defer resolveMu.Unlock()
		oldPath, oldReady = binaryPath, binaryReady
		binaryPath, binaryReady = path, ready
		return oldPath, oldReady
	}
	oldPath, oldReady := setYTDLPBinary(filepath.Join(bin, "yt-dlp"), true)
	t.Cleanup(func() { setYTDLPBinary(oldPath, oldReady) })
	return func() int {
		data, _ := os.ReadFile(calls)
		return strings.Count(string(data), "call")
	}
}

func stubTranslatePost(t *testing.T, fn func(text, lang string) (string, error)) {
	t.Helper()
	old := translatePost
	translatePost = func(_ context.Context, _ translate.Config, text, lang string) (string, error) { return fn(text, lang) }
	t.Cleanup(func() { translatePost = old })
}

func deliverTweet(t *testing.T, s *Service, lang string) (caption, translatedVia string, failed bool) {
	t.Helper()
	captions := make(chan string, 1)
	_, err := s.SubmitWithCallbacks(context.Background(),
		ClipRequest{URL: "https://x.com/u/status/42", Shorts: true, CaptionLang: lang},
		&ClipCallbacks{
			OnTranslation:       func(v string) { translatedVia = v },
			OnTranslationFailed: func() { failed = true },
			OnPostDone:          func(_ []PostMedia, c string) { captions <- c },
			OnError:             func(msg string) { t.Error(msg); captions <- "" },
		})
	require.NoError(t, err)
	select {
	case caption = <-captions:
	case <-time.After(5 * time.Second):
		t.Fatal("post was not delivered")
	}
	return caption, translatedVia, failed
}

func TestTweetCaptionTranslation(t *testing.T) {
	var mediaFetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mediaFetches.Add(1)
		_, _ = w.Write([]byte("img"))
	}))
	defer srv.Close()
	fetches := stubYTDLPTweet(t, `{"rest_id": "42", "legacy": {"full_text": "첫 줄\n\n둘째 줄 #수이",
		"extended_entities": {"media": [{"type": "photo", "url": "https://t.co/media", "media_url_https": "`+srv.URL+`/A.jpg"}]}}}`)

	s := newTestService(t)
	const original = "<b>첫 줄</b>\n\n둘째 줄 #수이"

	calls := 0
	stubTranslatePost(t, func(string, string) (string, error) { calls++; return "", errors.New("quota") })
	caption, via, failed := deliverTweet(t, s, "en")
	require.Equal(t, original, caption, "a failed translation keeps the original")
	require.True(t, failed)
	require.Empty(t, via)

	stubTranslatePost(t, func(text, lang string) (string, error) {
		calls++
		require.Equal(t, "첫 줄\n\n둘째 줄 #수이", text, "the whole tweet is translated")
		require.Equal(t, "en", lang)
		return "First line\n\nSecond line #수이", nil
	})
	caption, via, failed = deliverTweet(t, s, "en")
	require.False(t, failed)
	require.Equal(t, "<b>First line</b>\n\nSecond line #수이", caption, "a failure is retried")
	require.Contains(t, via, "gemini/")

	caption, _, _ = deliverTweet(t, s, "en")
	require.Equal(t, "<b>First line</b>\n\nSecond line #수이", caption)
	require.Equal(t, 2, calls, "a stored translation is reused")

	caption, via, _ = deliverTweet(t, s, "")
	require.Equal(t, original, caption, "no language keeps the full original text")
	require.Empty(t, via)
	require.Equal(t, 2, calls)
	require.Equal(t, 1, fetches(), "the tweet is fetched once")
	require.EqualValues(t, 1, mediaFetches.Load(), "media is downloaded once")
}

func TestUploadDoesNotBlockTheSamePostInAnotherLanguage(t *testing.T) {
	s := newTestService(t)
	s.SetConcurrency(2)
	stubTranslatePost(t, func(_, lang string) (string, error) { return "text in " + lang, nil })
	dir := s.workbenchDir("tw_42")
	p := filepath.Join(dir, "tw_42_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	m := newPostManifest("원문", nil, "<b>원문</b>", []PostMedia{{Path: p}})
	m.TweetText = "원문"
	m.save(filepath.Join(dir, "tw_42_post.json"))

	uploading, finishUpload := make(chan struct{}), make(chan struct{})
	_, err := s.SubmitWithCallbacks(context.Background(),
		ClipRequest{URL: "https://x.com/u/status/42", Shorts: true, CaptionLang: "ru"},
		&ClipCallbacks{OnPostDone: func([]PostMedia, string) { close(uploading); <-finishUpload }})
	require.NoError(t, err)
	defer waitForJobs(t, s)
	defer close(finishUpload)
	<-uploading

	caption, _, _ := deliverTweet(t, s, "en")
	require.Equal(t, "<b>text in en</b>", caption)
}

func TestTweetManifestWithoutTextIsRefetched(t *testing.T) {
	fetches := stubYTDLPTweet(t, `{"rest_id": "42", "legacy": {"full_text": "one\ntwo"}}`)

	s := newTestService(t)
	dir := s.workbenchDir("tw_42")
	p := filepath.Join(dir, "tw_42_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	newPostManifest("one", nil, "<b>one</b>", []PostMedia{{Path: p}}).save(filepath.Join(dir, "tw_42_post.json"))

	failed := make(chan string, 1)
	_, err := s.SubmitWithCallbacks(context.Background(), ClipRequest{URL: "https://x.com/u/status/42", Shorts: true},
		&ClipCallbacks{
			OnPostDone: func([]PostMedia, string) { failed <- "served the old manifest" },
			OnError:    func(string) { failed <- "" },
		})
	require.NoError(t, err)
	select {
	case msg := <-failed:
		require.Empty(t, msg)
	case <-time.After(5 * time.Second):
		t.Fatal("job did not finish")
	}
	require.Equal(t, 1, fetches())
}
