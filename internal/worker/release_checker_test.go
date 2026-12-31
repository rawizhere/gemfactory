package worker

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"log/slog"

	"github.com/stretchr/testify/require"

	"gemfactory/internal/service"
)

type fakeParser struct {
	err    error
	years  [][]int
	onCall func()
}

func (p *fakeParser) ParseReleasesForYears(_ context.Context, years []int) (int, error) {
	p.years = append(p.years, years)
	if p.onCall != nil {
		p.onCall()
	}
	return 0, p.err
}

type fakeSender struct {
	err  error
	sent []string
}

func (s *fakeSender) SendErr(_ context.Context, text string) error {
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, text)
	return nil
}

func newChecker(p *fakeParser, s *fakeSender, loc *time.Location) *ReleaseChecker {
	return NewReleaseChecker(p, slog.New(slog.DiscardHandler), time.Hour, s, loc)
}

func TestYearsToCheck(t *testing.T) {
	for month, want := range map[time.Month][]int{
		time.January:   {2026, 2025},
		time.February:  {2026},
		time.September: {2026},
		time.October:   {2026, 2027},
		time.December:  {2026, 2027},
	} {
		require.Equal(t, want, yearsToCheck(time.Date(2026, month, 15, 0, 0, 0, 0, time.UTC)), month)
	}
}

func TestCheckUsesTheConfiguredTimeZone(t *testing.T) {
	newYearsEve := time.Date(2026, time.December, 31, 20, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		loc  *time.Location
		want []int
	}{
		{time.UTC, []int{2026, 2027}},
		{time.FixedZone("KST", 9*3600), []int{2027, 2026}},
	} {
		p := &fakeParser{}
		w := newChecker(p, &fakeSender{}, tt.loc)
		w.now = func() time.Time { return newYearsEve }
		w.checkReleases(t.Context())
		require.Equal(t, [][]int{tt.want}, p.years)
	}
	require.Equal(t, time.Local, newChecker(&fakeParser{}, &fakeSender{}, nil).loc)
}

func TestAlertsOnceAndReportsRecoveryOnce(t *testing.T) {
	p, s := &fakeParser{err: errors.New("site is down")}, &fakeSender{}
	w := newChecker(p, s, nil)

	w.checkReleases(t.Context())
	w.checkReleases(t.Context())
	require.Len(t, s.sent, 1)
	require.Contains(t, s.sent[0], "site is down")

	p.err = nil
	w.checkReleases(t.Context())
	w.checkReleases(t.Context())
	require.Len(t, s.sent, 2)
	require.Contains(t, s.sent[1], "recovered")
}

func TestUndeliveredMessagesAreRetried(t *testing.T) {
	p, s := &fakeParser{err: errors.New("site is down")}, &fakeSender{err: errors.New("telegram is down")}
	w := newChecker(p, s, nil)

	w.checkReleases(t.Context())
	require.False(t, w.alerted, "a failed alert must not count as sent")
	s.err = nil
	w.checkReleases(t.Context())
	require.Len(t, s.sent, 1)

	p.err, s.err = nil, errors.New("telegram is down")
	w.checkReleases(t.Context())
	require.True(t, w.alerted, "a failed recovery message must not count as sent")
	s.err = nil
	w.checkReleases(t.Context())
	require.Len(t, s.sent, 2)
}

func TestShutdownDoesNotAlert(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	s := &fakeSender{}
	w := newChecker(&fakeParser{err: fmt.Errorf("fetch: %w", context.Canceled), onCall: cancel}, s, nil)
	w.checkReleases(ctx)
	require.Empty(t, s.sent)
	require.False(t, w.alerted)
}

func TestRequestTimeoutStillAlerts(t *testing.T) {
	s := &fakeSender{}
	newChecker(&fakeParser{err: fmt.Errorf("fetch: %w", context.DeadlineExceeded)}, s, nil).checkReleases(t.Context())
	require.Len(t, s.sent, 1)
}

func TestRunningParseKeepsTheHealthState(t *testing.T) {
	p, s := &fakeParser{err: errors.New("site is down")}, &fakeSender{}
	w := newChecker(p, s, nil)
	w.checkReleases(t.Context())

	p.err = service.ErrParseRunning
	w.checkReleases(t.Context())
	require.True(t, w.alerted)
	require.Len(t, s.sent, 1)

	healthy := &fakeSender{}
	newChecker(p, healthy, nil).checkReleases(t.Context())
	require.Empty(t, healthy.sent, "a skipped check is not a failure")
}

func TestStartChecksAfterTheDelayAndThenOnEveryTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		var calls atomic.Int32
		p := &fakeParser{onCall: func() { calls.Add(1) }}
		done := make(chan struct{})
		go func() {
			defer close(done)
			newChecker(p, &fakeSender{}, nil).Start(ctx)
		}()

		time.Sleep(startupDelay - time.Second)
		synctest.Wait()
		require.EqualValues(t, 0, calls.Load())

		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.EqualValues(t, 1, calls.Load())

		time.Sleep(time.Hour)
		synctest.Wait()
		require.EqualValues(t, 2, calls.Load())

		cancel()
		<-done
	})
}
