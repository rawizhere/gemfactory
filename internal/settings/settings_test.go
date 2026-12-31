package settings

import (
	"context"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/model"
)

type countingRepo struct {
	values map[string]string
	loads  int
}

func (r *countingRepo) GetAll(context.Context) ([]model.Config, error) {
	r.loads++
	out := make([]model.Config, 0, len(r.values))
	for k, v := range r.values {
		out = append(out, model.Config{Key: k, Value: v})
	}
	return out, nil
}

func (r *countingRepo) SetMany(_ context.Context, values map[string]string) error {
	maps.Copy(r.values, values)
	return nil
}

func TestProviderResolveAndCache(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CLIP_PRESET", "slow")
	t.Setenv("CLIP_CRF", "")
	repo := &countingRepo{values: map[string]string{"TG_FILE_LIMIT_MB": " 100 ", "CLIP_MAX_DURATION_SECONDS": "bad"}}
	p := New(repo)

	v, src := p.Resolve(ctx, TGFileLimitMB)
	require.Equal(t, []string{"100", "db"}, []string{v, src})
	v, src = p.Resolve(ctx, ClipPreset)
	require.Equal(t, []string{"slow", "env"}, []string{v, src})
	v, src = p.Resolve(ctx, ClipCRF)
	require.Equal(t, []string{"20", "default"}, []string{v, src})
	require.Equal(t, 300, p.Int(ctx, ClipMaxDurationSeconds), "unparseable falls back to the default")
	require.True(t, p.Bool(ctx, GrokEnabled))
	require.Equal(t, 1, repo.loads)

	require.NoError(t, p.SetMany(ctx, map[string]string{ClipCRF.Name: "25"}))
	require.Equal(t, 25, p.Int(ctx, ClipCRF))
	require.Equal(t, 2, repo.loads, "Set refreshes the cache")
}

func TestNilProviderUsesEnvAndDefaults(t *testing.T) {
	t.Setenv("GEMINI_MODEL", "")
	var p *Provider
	require.Equal(t, GeminiModel.Def, p.Value(context.Background(), GeminiModel))
}

func TestKeyCheck(t *testing.T) {
	v, err := ClipDeleteStatus.Check(" true ")
	require.NoError(t, err)
	require.Equal(t, "true", v)
	_, err = ClipDeleteStatus.Check("yes")
	require.Error(t, err)
	_, err = ClipCRF.Check("99")
	require.Error(t, err)
	v, err = ClipCRF.Check(" ")
	require.NoError(t, err, "empty clears and skips validation")
	require.Empty(t, v)
	require.Error(t, validateUserAgents("# only a comment\n"))
}

func TestOnChangeRunsAfterSet(t *testing.T) {
	p := New(&countingRepo{values: map[string]string{}})
	var seen int
	p.OnChange(func() { seen = p.Int(context.Background(), DownloadConcurrency) })
	require.NoError(t, p.SetMany(context.Background(), map[string]string{DownloadConcurrency.Name: "7"}))
	require.Equal(t, 7, seen, "the callback reads the new value")
}

func TestIntZero(t *testing.T) {
	t.Setenv("YTDLP_RETRIES", "0")
	t.Setenv("DOWNLOAD_RETENTION_HOURS", "0")
	var p *Provider
	require.Equal(t, 0, p.Int(context.Background(), YTDLPRetries), "zero is in the allowed range")
	require.Equal(t, 24, p.Int(context.Background(), DownloadRetentionHours), "zero is below the allowed range")
}

type flakyRepo struct {
	model.ConfigRepository
	err error
}

func (r *flakyRepo) GetAll(context.Context) ([]model.Config, error) {
	return []model.Config{{Key: "DOWNLOAD_CONCURRENCY", Value: "1"}}, r.err
}

func TestFailedReloadKeepsTheLastValues(t *testing.T) {
	repo := &flakyRepo{}
	p := New(repo)
	require.Equal(t, 1, p.Int(context.Background(), DownloadConcurrency))
	repo.err = errors.New("db down")
	p.Invalidate()
	require.Equal(t, 1, p.Int(context.Background(), DownloadConcurrency))
}

func TestReadsSkipInvalidValues(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CLIP_CRF", "30")
	t.Setenv("CLIP_PRESET", "")
	t.Setenv("CLIP_AUDIO_BITRATE", "")
	p := New(&countingRepo{values: map[string]string{
		"CLIP_CRF":            "99",
		"CLIP_PRESET":         "warp",
		"SCRAPER_USER_AGENTS": "# only a comment",
		"GROK_ENABLED":        "Off",
		"CLIP_DELETE_STATUS":  "YES",
		"TRANSLATION_TIMEOUT": "4m",
	}})
	v, src := p.Resolve(ctx, ClipCRF)
	require.Equal(t, []string{"30", "env"}, []string{v, src}, "out of range in the DB falls through to env")
	require.Equal(t, "fast", p.Value(ctx, ClipPreset))
	require.Equal(t, ScraperUserAgents.Def, p.Value(ctx, ScraperUserAgents))
	require.False(t, p.Bool(ctx, GrokEnabled))
	require.True(t, p.Bool(ctx, ClipDeleteStatus))
	require.Equal(t, 240, p.Int(ctx, TranslationTimeout), "a duration is read as seconds")
}

func TestProxyIsMasked(t *testing.T) {
	require.True(t, YTDLPProxy.Masked)
}

type slowRepo struct {
	model.ConfigRepository
	gate  chan struct{}
	loads atomic.Int32
	value atomic.Value
}

func (r *slowRepo) GetAll(context.Context) ([]model.Config, error) {
	r.loads.Add(1)
	v := r.value.Load().(string)
	<-r.gate
	return []model.Config{{Key: "CLIP_CRF", Value: v}}, nil
}

func TestConcurrentReadersShareOneLoad(t *testing.T) {
	repo := &slowRepo{gate: make(chan struct{})}
	repo.value.Store("25")
	p := New(repo)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	require.Equal(t, 20, p.Int(canceled, ClipCRF), "a canceled reader does not wait for the DB")

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { assert.Equal(t, 25, p.Int(context.Background(), ClipCRF)) })
	}
	close(repo.gate)
	wg.Wait()
	require.EqualValues(t, 1, repo.loads.Load())
}

func TestInvalidateDuringLoadReadsAgain(t *testing.T) {
	repo := &slowRepo{gate: make(chan struct{})}
	repo.value.Store("25")
	p := New(repo)
	got := make(chan int)
	go func() { got <- p.Int(context.Background(), ClipCRF) }()
	require.Eventually(t, func() bool { return repo.loads.Load() == 1 }, time.Second, time.Millisecond)
	repo.value.Store("26")
	p.Invalidate()
	close(repo.gate)
	require.Equal(t, 26, <-got)
}

func TestFailedLoadBacksOff(t *testing.T) {
	repo := &failingRepo{countingRepo: countingRepo{values: map[string]string{"CLIP_CRF": "25"}}, getErr: errors.New("db down")}
	p := New(repo)
	p.retryDelay = time.Hour
	for range 5 {
		require.Equal(t, 20, p.Int(t.Context(), ClipCRF))
	}
	require.Equal(t, 1, repo.loads)
	repo.getErr = nil
	p.Invalidate()
	require.Equal(t, 25, p.Int(t.Context(), ClipCRF), "Invalidate skips the pause")
}

type failingRepo struct {
	countingRepo
	getErr, setErr error
	batches        int
}

func (r *failingRepo) GetAll(ctx context.Context) ([]model.Config, error) {
	rows, _ := r.countingRepo.GetAll(ctx)
	return rows, r.getErr
}

func (r *failingRepo) SetMany(_ context.Context, values map[string]string) error {
	r.batches++
	if r.setErr != nil {
		return r.setErr
	}
	maps.Copy(r.values, values)
	return nil
}

func TestSetManyNotifiesOnceAndOnlyOnSuccess(t *testing.T) {
	repo := &failingRepo{countingRepo: countingRepo{values: map[string]string{}}}
	p := New(repo)
	calls := 0
	p.OnChange(func() { calls++ })

	require.NoError(t, p.SetMany(t.Context(), map[string]string{"CLIP_CRF": " 25 ", "SUBS_CRF": "26"}))
	require.Equal(t, 1, calls)
	require.Equal(t, 1, repo.batches)
	require.Equal(t, 25, p.Int(t.Context(), ClipCRF))

	require.Error(t, p.SetMany(t.Context(), map[string]string{"CLIP_CRF": "99", "SUBS_CRF": "21"}), "one bad value refuses the batch")
	require.Equal(t, 1, repo.batches)

	repo.setErr = errors.New("db down")
	require.Error(t, p.SetMany(t.Context(), map[string]string{"CLIP_CRF": "30"}))
	require.Equal(t, 1, calls)

	require.ErrorIs(t, New(nil).SetMany(t.Context(), map[string]string{"CLIP_CRF": "30"}), ErrNoStore)
}

func TestAdminIdentity(t *testing.T) {
	ctx := t.Context()
	repo := &failingRepo{countingRepo: countingRepo{values: map[string]string{}}, getErr: errors.New("db down")}
	p := New(repo)
	_, err := p.AdminIDWithStatus(ctx, "boss")
	require.Error(t, err, "an unreadable table is not the same as an unknown admin")

	repo.getErr = nil
	p.Invalidate()
	id, err := p.AdminIDWithStatus(ctx, "boss")
	require.NoError(t, err)
	require.Zero(t, id)

	require.NoError(t, p.SetAdminIdentity(ctx, 42, "@Boss"))
	require.Equal(t, 1, repo.batches)
	id, err = p.AdminIDWithStatus(ctx, "@boss")
	require.NoError(t, err)
	require.EqualValues(t, 42, id)
	id, err = p.AdminIDWithStatus(ctx, "someone")
	require.NoError(t, err)
	require.Zero(t, id)

	repo.getErr = errors.New("db down")
	p.Invalidate()
	id, err = p.AdminIDWithStatus(ctx, "boss")
	require.NoError(t, err, "a known admin survives a DB outage")
	require.EqualValues(t, 42, id)
	_, err = p.AdminIDWithStatus(ctx, "someone")
	require.Error(t, err)
}
