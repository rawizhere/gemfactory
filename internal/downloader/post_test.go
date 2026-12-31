package downloader

import (
	"context"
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

	for range 2 {
		w := newRecorder()
		require.NoError(t, s.Submit(context.Background(), req, w))
		res := w.wait(t)
		require.True(t, res.Post)
		require.Equal(t, media, res.Media)
	}
}

func TestJobAccessIsRaceFree(t *testing.T) {
	s := newTestService(t)
	req := ClipRequest{URL: "https://www.instagram.com/p/RACE1/", Shorts: true}

	dir := s.workbenchDir("ig_RACE1")
	p := filepath.Join(dir, "ig_RACE1_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	newPostManifest("title", []string{"#tag"}, "caption", []PostMedia{{Path: p}}).save(filepath.Join(dir, "ig_RACE1_post.json"))

	first, second := newRecorder(), newRecorder()
	require.NoError(t, s.Submit(context.Background(), req, first))
	require.NoError(t, s.Submit(context.Background(), req, second))
	require.Len(t, first.wait(t).Media, 1)
	require.Len(t, second.wait(t).Media, 1, "each requester gets the post")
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

func newTweetService(t *testing.T, response string) (s *Service, fetches *atomic.Int32) {
	s, fetches = newTestService(t), new(atomic.Int32)
	s.ytdlp.run = func(_ context.Context, r ytdlpRun) ([]byte, string, error) {
		fetches.Add(1)
		return nil, "", os.WriteFile(filepath.Join(r.dir, "tweet.dump"), []byte(response), 0644)
	}
	return s, fetches
}

func stubTranslatePost(s *Service, fn func(text, lang string) (string, error)) {
	s.translatePost = func(_ context.Context, _ translate.Config, text, lang string) (string, error) { return fn(text, lang) }
}

func deliverTweet(t *testing.T, s *Service, lang string) (res Result, translatedVia string) {
	t.Helper()
	w := newRecorder()
	require.NoError(t, s.Submit(context.Background(), ClipRequest{URL: "https://x.com/u/status/42", Shorts: true, CaptionLang: lang}, w))
	res = w.wait(t)
	return res, w.last().Translator
}

func TestTweetCaptionTranslation(t *testing.T) {
	var mediaFetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mediaFetches.Add(1)
		_, _ = w.Write([]byte("img"))
	}))
	defer srv.Close()
	s, fetches := newTweetService(t, `{"rest_id": "42", "legacy": {"full_text": "첫 줄\n\n둘째 줄 #수이",
		"extended_entities": {"media": [{"type": "photo", "url": "https://t.co/media", "media_url_https": "`+srv.URL+`/A.jpg"}]}}}`)

	const original = "<b>첫 줄</b>\n\n둘째 줄 #수이"

	calls := 0
	stubTranslatePost(s, func(string, string) (string, error) { calls++; return "", errors.New("quota") })
	res, via := deliverTweet(t, s, "en")
	require.Equal(t, original, res.Caption, "a failed translation keeps the original")
	require.True(t, res.TranslationFailed)
	require.Empty(t, via)

	stubTranslatePost(s, func(text, lang string) (string, error) {
		calls++
		require.Equal(t, "첫 줄\n\n둘째 줄 #수이", text, "the whole tweet is translated")
		require.Equal(t, "en", lang)
		return "First line\n\nSecond line #수이", nil
	})
	res, via = deliverTweet(t, s, "en")
	require.False(t, res.TranslationFailed)
	require.Equal(t, "<b>First line</b>\n\nSecond line #수이", res.Caption, "a failure is retried")
	require.Contains(t, via, "gemini/")

	s.mu.Lock()
	clear(s.jobs)
	s.mu.Unlock()
	res, _ = deliverTweet(t, s, "en")
	require.Equal(t, "<b>First line</b>\n\nSecond line #수이", res.Caption)
	require.Equal(t, 2, calls, "a stored translation is reused")

	res, via = deliverTweet(t, s, "")
	require.Equal(t, original, res.Caption, "no language keeps the full original text")
	require.Empty(t, via)
	require.Equal(t, 2, calls)
	require.EqualValues(t, 1, fetches.Load(), "the tweet is fetched once")
	require.EqualValues(t, 1, mediaFetches.Load(), "media is downloaded once")
}

type slowUpload struct {
	*recorder
	started, finish chan struct{}
}

func (u slowUpload) Done(Result) {
	close(u.started)
	<-u.finish
}

func TestUploadDoesNotBlockTheSamePostInAnotherLanguage(t *testing.T) {
	s := newTestService(t)
	stubTranslatePost(s, func(_, lang string) (string, error) { return "text in " + lang, nil })
	dir := s.workbenchDir("tw_42")
	p := filepath.Join(dir, "tw_42_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	m := newPostManifest("원문", nil, "<b>원문</b>", []PostMedia{{Path: p}})
	m.TweetText = "원문"
	m.save(filepath.Join(dir, "tw_42_post.json"))

	upload := slowUpload{newRecorder(), make(chan struct{}), make(chan struct{})}
	require.NoError(t, s.Submit(context.Background(), ClipRequest{URL: "https://x.com/u/status/42", Shorts: true, CaptionLang: "ru"}, upload))
	defer close(upload.finish)
	<-upload.started

	res, _ := deliverTweet(t, s, "en")
	require.Equal(t, "<b>text in en</b>", res.Caption)
}

func TestTweetManifestWithoutTextIsRefetched(t *testing.T) {
	s, fetches := newTweetService(t, `{"rest_id": "42", "legacy": {"full_text": "one\ntwo"}}`)
	dir := s.workbenchDir("tw_42")
	p := filepath.Join(dir, "tw_42_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	newPostManifest("one", nil, "<b>one</b>", []PostMedia{{Path: p}}).save(filepath.Join(dir, "tw_42_post.json"))

	w := newRecorder()
	require.NoError(t, s.Submit(context.Background(), ClipRequest{URL: "https://x.com/u/status/42", Shorts: true}, w))
	select {
	case <-w.done:
		t.Fatal("served the old manifest")
	case <-w.failed:
	case <-time.After(5 * time.Second):
		t.Fatal("job did not finish")
	}
	require.EqualValues(t, 1, fetches.Load())
}

func TestUnavailableTweetSaysWhy(t *testing.T) {
	for response, want := range map[string]string{
		`{"__typename": "TweetTombstone"}`:                 "no data from X: the post is deleted or hidden",
		`{"rest_id": "42", "legacy": {"full_text": "hi"}}`: "post has no photos or videos",
	} {
		s, _ := newTweetService(t, response)
		require.Equal(t, want, failure(t, s, DirectRequest("https://x.com/u/status/42", "")))
	}
}

func TestCaptionLanguagesGetSeparateJobs(t *testing.T) {
	s := newTestService(t)
	release := make(chan struct{})
	stubTranslatePost(s, func(_, lang string) (string, error) { <-release; return "text in " + lang, nil })
	dir := s.workbenchDir("tw_42")
	p := filepath.Join(dir, "tw_42_1.jpg")
	require.NoError(t, os.WriteFile(p, []byte("img"), 0644))
	m := newPostManifest("원문", nil, "<b>원문</b>", []PostMedia{{Path: p}})
	m.TweetText = "원문"
	m.save(filepath.Join(dir, "tw_42_post.json"))

	ru, en := newRecorder(), newRecorder()
	for lang, w := range map[string]*recorder{"ru": ru, "en": en} {
		require.NoError(t, s.Submit(context.Background(), ClipRequest{URL: "https://x.com/u/status/42", Shorts: true, CaptionLang: lang}, w))
	}
	close(release)
	require.Equal(t, "<b>text in ru</b>", ru.wait(t).Caption)
	require.Equal(t, "<b>text in en</b>", en.wait(t).Caption)
}
