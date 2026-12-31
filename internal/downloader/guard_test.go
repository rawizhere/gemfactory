package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0755))
}

// fakeFFmpeg installs shell ffmpeg and ffprobe; the ffmpeg log holds one argument line per call.
func fakeFFmpeg(t *testing.T, ffmpeg, ffprobe string) (log func() []string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "calls")
	writeScript(t, filepath.Join(dir, "ffmpeg"), "for a; do out=$a; done\necho \"$@\" >> "+logPath+"\n"+ffmpeg)
	writeScript(t, filepath.Join(dir, "ffprobe"), ffprobe)
	t.Setenv("FFMPEG_BINARY", filepath.Join(dir, "ffmpeg"))
	return func() []string {
		data, _ := os.ReadFile(logPath)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
}

func valueAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func metaRunner(f *fakeYTDLP, info map[string]any) runner {
	return func(ctx context.Context, r ytdlpRun) ([]byte, string, error) {
		if !slices.Contains(r.args, "--write-info-json") {
			return f.run(ctx, r)
		}
		data, _ := json.Marshal(info)
		return nil, "", os.WriteFile(valueAfter(r.args, "-o")+".info.json", data, 0644)
	}
}

func (f *fakeYTDLP) call(flag string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, args := range f.calls {
		if slices.Contains(args, flag) {
			return args
		}
	}
	return nil
}

func failure(t *testing.T, s *Service, req ClipRequest) string {
	t.Helper()
	w := newRecorder()
	require.NoError(t, s.Submit(context.Background(), req, w))
	select {
	case msg := <-w.failed:
		return msg
	case <-w.done:
		t.Fatal("job succeeded")
	case <-time.After(5 * time.Second):
		t.Fatal("job hangs")
	}
	return ""
}

func TestShortsIntervalIsCutAndVerticalIsCappedByWidth(t *testing.T) {
	fakeFFmpeg(t, "echo x > \"$out\"", "exit 1")
	f := &fakeYTDLP{}
	s := newFakeService(t, f)
	s.ytdlp.run = metaRunner(f, map[string]any{"id": "x", "title": "T", "duration": 60, "width": 1080, "height": 1920})

	w := newRecorder()
	require.NoError(t, s.Submit(context.Background(), ClipRequest{URL: shortURL, Start: "0:10", End: "0:25", Shorts: true}, w))
	res := w.wait(t)

	args := f.call("--load-info-json")
	require.Equal(t, "*00:00:10.000-00:00:25.000", valueAfter(args, "--download-sections"))
	require.Equal(t, "bestvideo+bestaudio/best", formatSelector("", true, true, false, true))
	require.Contains(t, valueAfter(args, "-f"), "avc1")
	require.Empty(t, res.Caption, "a cut interval of a short gets no full-video caption")
	require.Contains(t, filepath.Base(res.Media[0].Path), "_000010-000-000025-000")

	w = newRecorder()
	f.calls = nil
	require.NoError(t, s.Submit(context.Background(), ClipRequest{URL: "https://youtu.be/abc123XYZ_-", Start: "0:10", End: "0:25"}, w))
	w.wait(t)
	require.Contains(t, valueAfter(f.call("--load-info-json"), "-f"), "width<=1080", "vertical video is capped by width")
}

func TestShortsCaptionIsTheSameFromCache(t *testing.T) {
	fakeFFmpeg(t, "echo x > \"$out\"", "exit 1")
	f := &fakeYTDLP{}
	s := newFakeService(t, f)
	s.ytdlp.run = metaRunner(f, map[string]any{"id": "x", "title": "Base", "alt_title": "A <b>", "tags": []string{"a", "b", "c", "d", "e", "f g"}})

	var captions []string
	for range 2 {
		w := newRecorder()
		require.NoError(t, s.Submit(context.Background(), DirectRequest(shortURL, ""), w))
		captions = append(captions, w.wait(t).Caption)
		require.Equal(t, "A <b>", w.last().Title)
		require.Len(t, w.last().Hashtags, 6)
	}
	require.Equal(t, []string{"<b>A &lt;b&gt;</b>\n\n#a #b #c #d #e", "<b>A &lt;b&gt;</b>\n\n#a #b #c #d #e"}, captions)

	w := newRecorder()
	require.NoError(t, s.Submit(context.Background(), DirectRequest(shortURL, "nodesc "+shortURL), w))
	require.Empty(t, w.wait(t).Caption)
}

func TestBaseArgsKeepRetriesTimeoutsAndPlayerClients(t *testing.T) {
	t.Setenv("YTDLP_SOCKET_TIMEOUT", "7")
	t.Setenv("YTDLP_RETRIES", "2")
	args := newTestService(t).ytdlp.baseArgs(context.Background(), "")
	require.Contains(t, args, "youtube:player_client=default,mweb,web_safari")
	require.Equal(t, "3", valueAfter(args, "--extractor-retries"))
	require.Equal(t, "2", valueAfter(args, "--retries"))
	require.Equal(t, "3", valueAfter(args, "--fragment-retries"))
	require.Equal(t, "7", valueAfter(args, "--socket-timeout"))
	require.Equal(t, "ffmpeg_i:-rw_timeout 7000000", valueAfter(args, "--downloader-args"))
	require.Contains(t, args, "--ignore-config")
}

func TestFailedDownloadIsRetriedOnce(t *testing.T) {
	t.Setenv("YTDLP_CDN_STRATEGY", "off")
	for name, c := range map[string]struct {
		err   error
		calls int
	}{
		"transient": {errors.New("boom"), 2},
		"permanent": {newYTDLPError(errors.New("exit status 1"), "Private video"), 1},
	} {
		f := &fakeYTDLP{fail: c.err}
		s := newFakeService(t, f)
		require.Error(t, s.ytdlp.download(context.Background(), dlOpts{req: ClipRequest{URL: shortURL}, out: filepath.Join(t.TempDir(), "a.mp4")}), name)
		require.Len(t, f.calls, c.calls, name)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, sleep(ctx, time.Hour), context.Canceled, "the retry pause ends with the job")
}

func TestIncompleteStreamIsFetchedAnotherWay(t *testing.T) {
	t.Setenv("YTDLP_CDN_STRATEGY", "off")
	seen := filepath.Join(t.TempDir(), "seen")
	fakeFFmpeg(t, "", "if [ -e "+seen+" ]; then d=10; else d=1; : > "+seen+"; fi\necho '{\"format\":{\"duration\":\"'$d'\"}}'")
	f := &fakeYTDLP{}
	s := newFakeService(t, f)

	out := filepath.Join(t.TempDir(), "a.mp4")
	require.NoError(t, s.ytdlp.download(context.Background(), dlOpts{req: ClipRequest{URL: shortURL}, out: out, endMs: 10000}))
	require.Len(t, f.calls, 2)
	require.NotContains(t, f.calls[0], "youtube:player_client=web_safari,android")
	require.Contains(t, f.calls[1], "youtube:player_client=web_safari,android")
	require.FileExists(t, out)
}

func TestEncodeIsCappedAndRetriedOnOvershoot(t *testing.T) {
	t.Setenv("TG_FILE_LIMIT_MB", "1")
	seen := filepath.Join(t.TempDir(), "seen")
	calls := fakeFFmpeg(t, "if [ -e "+seen+" ]; then echo x > \"$out\"; else : > "+seen+"; head -c 2000000 /dev/zero > \"$out\"; fi", "exit 1")
	clip := filepath.Join(t.TempDir(), "a.mp4")

	_, err := newTestService(t).ReencodeWithSubs(context.Background(), clip, "/s.vtt", false, 2000, nil, nil)
	require.NoError(t, err)
	lines := calls()
	require.Len(t, lines, 2)
	rate := func(line string) (n int) {
		_, _ = fmt.Sscanf(valueAfter(strings.Fields(line), "-maxrate"), "%dk", &n)
		return n
	}
	require.Positive(t, rate(lines[0]), "CRF alone ignores the size budget")
	require.Less(t, rate(lines[1]), rate(lines[0]))
}

func TestFailedEncodeLeavesNothingInTheCache(t *testing.T) {
	fakeFFmpeg(t, "echo partial > \"$out\"; exit 1", "exit 1")
	s := newFakeService(t, &fakeYTDLP{})
	msg := failure(t, s, ClipRequest{URL: shortURL, Start: "0:01", End: "0:05"})
	require.Equal(t, "Media processing failed. Try again later or choose a shorter interval.", msg)
	left, err := filepath.Glob(filepath.Join(s.dataDir, "*", "*_000001*"))
	require.NoError(t, err)
	require.Empty(t, left)
}

func TestTooLongFullAudioIsRejectedBeforeDownload(t *testing.T) {
	f := &fakeYTDLP{}
	s := newFakeService(t, f)
	s.ytdlp.run = metaRunner(f, map[string]any{"id": "x", "duration": 3 * 3600})
	msg := failure(t, s, ClipRequest{URL: "https://youtu.be/abc123XYZ_-", AudioOnly: true})
	require.Contains(t, msg, "too long for a full MP3")
	require.Empty(t, f.calls)
}

func TestJobRunsUnderATimeout(t *testing.T) {
	s := newFakeService(t, &fakeYTDLP{})
	left := make(chan time.Duration, 1)
	s.ytdlp.run = func(ctx context.Context, _ ytdlpRun) ([]byte, string, error) {
		d, _ := ctx.Deadline()
		left <- time.Until(d)
		return nil, "", errors.New("stop")
	}
	failure(t, s, DirectRequest(shortURL, ""))
	got := <-left
	require.Positive(t, got, "a hung tool must not hold the slot forever")
	require.LessOrEqual(t, got, jobTimeout)
}

func TestToolTimeoutKillsItsChildren(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, "yt-dlp"), "sleep 20 &\nwait")
	fakeFFmpeg(t, "sleep 20 &\nwait", "exit 1")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for name, run := range map[string]func(ctx context.Context) error{
		"yt-dlp": func(ctx context.Context) error {
			_, _, err := execYTDLP(ctx, ytdlpRun{args: []string{"x"}})
			return err
		},
		"ffmpeg": func(ctx context.Context) error { return runFFmpeg(ctx, []string{"out"}, 0, nil) },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		start := time.Now()
		require.Error(t, run(ctx), name)
		cancel()
		require.Less(t, time.Since(start), 5*time.Second, name)
	}
}

func TestURLReachesYTDLPOnlyCanonicalAndAfterDashDash(t *testing.T) {
	t.Setenv("YTDLP_CDN_STRATEGY", "off")
	const dirty, canonical = "https://youtu.be/abc123XYZ_-?x=--exec", "https://www.youtube.com/watch?v=abc123XYZ_-"
	s := newTestService(t)
	var got [][]string
	s.ytdlp.run = func(_ context.Context, r ytdlpRun) ([]byte, string, error) {
		got = append(got, r.args)
		return nil, "", errNeedCookies
	}
	ctx := context.Background()
	entryPoints := map[string]func(url string){
		"writeInfo": func(u string) { _ = s.ytdlp.writeInfo(ctx, u, "b", "") },
		"infoJSON":  func(u string) { _, _ = s.ytdlp.infoJSON(ctx, u, "") },
		"savePages": func(u string) { _ = s.ytdlp.savePages(ctx, u, t.TempDir(), "") },
		"subtitles": func(u string) { _ = s.ytdlp.subtitles(ctx, u, "en", "b", "") },
		"download": func(u string) {
			_ = s.ytdlp.download(ctx, dlOpts{req: ClipRequest{URL: u}, out: filepath.Join(t.TempDir(), "a.mp4")})
		},
	}
	for name, call := range entryPoints {
		got = nil
		call(dirty)
		require.Len(t, got, 1, name)
		require.Equal(t, []string{"--", canonical}, got[0][len(got[0])-2:], name)
		require.NotContains(t, got[0], dirty, name)

		got = nil
		for _, hostile := range []string{"--exec=id;#https://youtu.be/abc123XYZ_-", "-U", "file:///etc/passwd", "https://evil.example/--exec"} {
			call(hostile)
		}
		require.Empty(t, got, "%s must not run yt-dlp for a hostile URL", name)
	}
}

func TestVariantSeparatesSettings(t *testing.T) {
	path := func(crf string) string {
		t.Setenv("CLIP_CRF", crf)
		fakeFFmpeg(t, "echo x > \"$out\"", "exit 1")
		s := newFakeService(t, &fakeYTDLP{})
		w := newRecorder()
		require.NoError(t, s.Submit(context.Background(), DirectRequest(shortURL, ""), w))
		return filepath.Base(w.wait(t).Media[0].Path)
	}
	require.NotEqual(t, path("20"), path("21"), "new encode settings must not hit the old cache")
	require.Equal(t, path("20"), path("20"))
}

func TestCleanupKeepsRunningAndRecentJobsInMemory(t *testing.T) {
	s := newTestService(t)
	for i := range 120 {
		id := fmt.Sprintf("j%d", i)
		status := statusDone
		if i == 3 {
			status = statusRunning
		}
		s.jobs[id] = &job{id: id, videoID: id, status: status}
		s.order = append(s.order, id)
	}
	s.CleanupOnce(context.Background())
	require.Len(t, s.jobs, 51)
	require.Len(t, s.order, 51)
	require.Equal(t, []string{"j3", "j70"}, s.order[:2])
}

func TestStorageUsageAndCleanCountNestedFiles(t *testing.T) {
	s := newTestService(t)
	b, n, err := s.GetStorageUsage()
	require.NoError(t, err)
	require.Zero(t, b+int64(n))
	require.NoError(t, os.MkdirAll(filepath.Join(s.dataDir, "v", "sub"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(s.dataDir, "v", "sub", "a"), []byte("abc"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(s.dataDir, "top"), []byte("de"), 0644))
	b, n, err = s.GetStorageUsage()
	require.NoError(t, err)
	require.Equal(t, []int64{5, 2}, []int64{b, int64(n)})
	b, n, err = s.CleanStorage()
	require.NoError(t, err)
	require.Equal(t, []int64{5, 2}, []int64{b, int64(n)})
}
