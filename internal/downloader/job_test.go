package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
	"gemfactory/internal/settings"
)

type recorder struct {
	mu     sync.Mutex
	state  JobState
	done   chan Result
	failed chan string
}

func newRecorder() *recorder {
	return &recorder{done: make(chan Result, 2), failed: make(chan string, 2)}
}

func (r *recorder) Update(s JobState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state = s
}

func (r *recorder) last() JobState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

func (r *recorder) Done(res Result) { r.done <- res }
func (r *recorder) Fail(msg string) { r.failed <- msg }

func (r *recorder) wait(t *testing.T) Result {
	t.Helper()
	select {
	case res := <-r.done:
		return res
	case msg := <-r.failed:
		t.Fatalf("job failed: %s", msg)
	case <-time.After(5 * time.Second):
		t.Fatal("result was not delivered")
	}
	return Result{}
}

type fakeYTDLP struct {
	mu      sync.Mutex
	calls   [][]string
	fail    error
	release chan struct{}
}

func (f *fakeYTDLP) run(_ context.Context, r ytdlpRun) ([]byte, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, r.args)
	f.mu.Unlock()
	if f.fail != nil {
		return nil, "", f.fail
	}
	out := r.args[slices.Index(r.args, "-o")+1]
	if slices.Contains(r.args, "--write-info-json") {
		info, _ := json.Marshal(map[string]any{"id": "x", "title": "Song", "tags": []string{"kpop"}, "duration": 20})
		return nil, "", os.WriteFile(out+".info.json", info, 0644)
	}
	if f.release != nil {
		<-f.release
	}
	return nil, "", os.WriteFile(strings.Replace(out, "%(ext)s", "mp4", 1), []byte("not a real video"), 0644)
}

func (f *fakeYTDLP) count(flag string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, args := range f.calls {
		if slices.Contains(args, flag) {
			n++
		}
	}
	return n
}

func newFakeService(t *testing.T, f *fakeYTDLP) *Service {
	t.Helper()
	s := newTestService(t)
	s.ytdlp.run = f.run
	noWait := func(context.Context, time.Duration) error { return nil }
	s.ytdlp.wait, s.subs.wait = noWait, noWait
	return s
}

const shortURL = "https://www.youtube.com/shorts/abc123XYZ_-"

func TestEveryRequesterOfARunningJobGetsTheFile(t *testing.T) {
	f := &fakeYTDLP{release: make(chan struct{})}
	s := newFakeService(t, f)
	req := DirectRequest(shortURL, "")

	first, second := newRecorder(), newRecorder()
	require.NoError(t, s.Submit(context.Background(), req, first))
	require.Eventually(t, func() bool { return first.last().Stage == StageDownload }, 5*time.Second, time.Millisecond)

	require.NoError(t, s.Submit(context.Background(), req, second))
	require.Eventually(t, func() bool { return second.last().Title == "Song" }, 5*time.Second, time.Millisecond, "a late requester sees what is already known")
	require.NotEmpty(t, second.last().Hashtags)
	close(f.release)

	res := first.wait(t)
	require.Equal(t, res, second.wait(t))
	require.FileExists(t, res.Media[0].Path)
	require.Equal(t, 1, f.count("--write-info-json"))
	require.Zero(t, f.count("-J"), "the CDN choice reuses the saved info.json")
	require.Equal(t, 1, f.count("--load-info-json"), "one download for both")

	third := newRecorder()
	require.NoError(t, s.Submit(context.Background(), req, third))
	require.Equal(t, res, third.wait(t))
	require.Equal(t, 1, f.count("--load-info-json"))
}

type blockedRecorder struct {
	*recorder
	unblock chan struct{}
}

func (b blockedRecorder) Update(s JobState) {
	<-b.unblock
	b.recorder.Update(s)
}

func TestSlowChatDelaysOnlyItself(t *testing.T) {
	s := newFakeService(t, &fakeYTDLP{})
	req := DirectRequest(shortURL, "")
	slow, quick := blockedRecorder{newRecorder(), make(chan struct{})}, newRecorder()
	require.NoError(t, s.Submit(context.Background(), req, slow))
	require.NoError(t, s.Submit(context.Background(), req, quick))

	res := quick.wait(t)
	require.Empty(t, slow.done, "the result waits for the hanging update")
	close(slow.unblock)
	require.Equal(t, res, slow.wait(t))
	require.Equal(t, StageUpload, slow.last().Stage, "the last state is shown before the result")
}

func TestCDNFallbackAsksYouTubeAgainWhenTheSavedInfoFails(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "x.info.json")
	require.NoError(t, os.WriteFile(saved, []byte(`{"url": "https://example.com/v"}`), 0644))
	f := &fakeYTDLP{fail: errors.New("no info")}
	s := newFakeService(t, f)

	err := s.ytdlp.downloadWithFallbackCDN(context.Background(), dlOpts{req: ClipRequest{URL: shortURL}, infoPath: saved}, errVideoServerDown)
	require.ErrorIs(t, err, errVideoServerDown)
	require.Equal(t, 1, f.count("-J"))

	require.Error(t, s.ytdlp.downloadFallbackFirst(context.Background(), dlOpts{req: ClipRequest{URL: shortURL}, out: filepath.Join(t.TempDir(), "x.mp4"), infoPath: saved}))
	require.Equal(t, 2, f.count("-J"))
}

func TestClampedClipIsMadeOnce(t *testing.T) {
	f := &fakeYTDLP{release: make(chan struct{})}
	s := newFakeService(t, f)
	first, second := newRecorder(), newRecorder()
	req := ClipRequest{URL: "https://youtu.be/abc123XYZ_-", Start: "0:10", End: "0:25", AudioOnly: true}
	require.NoError(t, s.Submit(context.Background(), req, first))
	req.End = "0:30"
	require.NoError(t, s.Submit(context.Background(), req, second))
	require.Eventually(t, func() bool { return first.last().Title != "" && second.last().Title != "" }, 5*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 1, f.count("--load-info-json"), "the second job waits for the same output file")
	close(f.release)
	for _, w := range []*recorder{first, second} {
		select {
		case <-w.done:
		case <-w.failed:
		case <-time.After(5 * time.Second):
			t.Fatal("job hangs")
		}
	}
}

func TestFailedJobReportsTheCauseAndStartsOver(t *testing.T) {
	f := &fakeYTDLP{fail: newYTDLPError(errors.New("exit status 1"), "ERROR: Private video")}
	s := newFakeService(t, f)
	for range 2 {
		w := newRecorder()
		require.NoError(t, s.Submit(context.Background(), DirectRequest(shortURL, ""), w))
		select {
		case msg := <-w.failed:
			require.Equal(t, string(errPrivate), msg)
		case <-time.After(5 * time.Second):
			t.Fatal("no failure reported")
		}
	}
}

type memRepo struct {
	mu   sync.Mutex
	vals map[string]string
}

func (m *memRepo) GetAll(context.Context) ([]model.Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.Config
	for k, v := range m.vals {
		out = append(out, model.Config{Key: k, Value: v})
	}
	return out, nil
}

func (m *memRepo) SetMany(_ context.Context, values map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.Copy(m.vals, values)
	return nil
}

func TestWaitingJobStartsWhenConcurrencyGrows(t *testing.T) {
	ctx := context.Background()
	cfg := settings.New(&memRepo{vals: map[string]string{"DOWNLOAD_CONCURRENCY": "1"}})
	s := NewService(nil, cfg, t.TempDir(), newTestService(t).logger)
	if err := s.acquireSlot(ctx); err != nil {
		t.Fatalf("failed to acquire initial slot: %v", err)
	}
	got := make(chan struct{})
	go func() {
		if err := s.acquireSlot(ctx); err == nil {
			close(got)
		}
	}()
	select {
	case <-got:
		t.Fatal("the second job must wait at a limit of 1")
	case <-time.After(50 * time.Millisecond):
	}
	require.NoError(t, cfg.Set(ctx, settings.DownloadConcurrency.Name, "2"))
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting job did not notice the new limit")
	}
}

func TestLongUploadKeepsItsFilesAndOneOrderEntry(t *testing.T) {
	s := newFakeService(t, &fakeYTDLP{})
	req := DirectRequest(shortURL, "")
	upload := slowUpload{newRecorder(), make(chan struct{}), make(chan struct{})}
	require.NoError(t, s.Submit(context.Background(), req, upload))
	<-upload.started

	s.mu.Lock()
	for _, j := range s.jobs {
		j.finishedAt = time.Now().Add(-time.Hour)
	}
	s.mu.Unlock()
	_, removed, err := s.CleanStorage()
	require.NoError(t, err)
	require.Zero(t, removed, "an upload longer than the grace period still needs its file")
	close(upload.finish)

	w := newRecorder()
	require.NoError(t, s.Submit(context.Background(), req, w))
	w.wait(t)
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Len(t, s.order, 1)
}
