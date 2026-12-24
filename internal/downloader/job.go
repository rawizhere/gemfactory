package downloader

import (
	"log/slog"
	"os"
	"sync"
	"time"
)

type jobStatus string

const (
	statusRunning jobStatus = "running"
	statusDone    jobStatus = "done"
	statusFailed  jobStatus = "failed"
)

type Stage string

const (
	StageQueued    Stage = "queued"
	StageMetadata  Stage = "metadata"
	StageSubtitles Stage = "subtitles"
	StageTranslate Stage = "translate"
	StageDownload  Stage = "download"
	StageReencode  Stage = "reencode"
	StageUpload    Stage = "upload"
)

type ProgressUpdate struct {
	Percent int
	Speed   string
	ETA     string
	Size    string
}

type JobState struct {
	Stage      Stage
	Detail     string
	Progress   ProgressUpdate
	Title      string
	Hashtags   []string
	Translator string
}

type Result struct {
	Media   []PostMedia
	Caption string
	Post    bool

	TranslationFailed bool
}

// Watcher follows one submitted request. Its calls never overlap; Update gets the latest state, and the last call is either Done or Fail.
type Watcher interface {
	Update(state JobState)
	Done(res Result)
	Fail(message string)
}

type watching struct {
	Watcher
	latest  chan JobState
	stopped chan struct{}
}

func watch(w Watcher) *watching {
	wt := &watching{Watcher: w, latest: make(chan JobState, 1), stopped: make(chan struct{})}
	go func() {
		defer close(wt.stopped)
		for st := range wt.latest {
			w.Update(st)
		}
	}()
	return wt
}

func (w *watching) showLocked(st JobState) {
	select {
	case <-w.latest:
	default:
	}
	w.latest <- st
}

func (w *watching) close() {
	close(w.latest)
	<-w.stopped
}

type job struct {
	id      string
	videoID string
	req     ClipRequest

	status     jobStatus
	state      JobState
	watchers   []*watching
	shown      ProgressUpdate
	shownAt    time.Time
	result     Result
	finishedAt time.Time
}

func (j *job) notifyLocked() {
	for _, w := range j.watchers {
		w.showLocked(j.state)
	}
}

func (s *Service) update(j *job, change func(st *JobState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&j.state)
	j.notifyLocked()
}

func (s *Service) setStage(j *job, stage Stage, detail string) {
	s.update(j, func(st *JobState) {
		st.Stage, st.Detail, st.Progress = stage, detail, ProgressUpdate{}
		j.shown, j.shownAt = ProgressUpdate{}, time.Time{}
	})
}

func (s *Service) reportProgress(j *job, p ProgressUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.state.Progress = p
	if j.shownAt.IsZero() ||
		time.Since(j.shownAt) >= 1500*time.Millisecond &&
			(max(p.Percent-j.shown.Percent, j.shown.Percent-p.Percent) >= 5 || p.Speed != j.shown.Speed) ||
		p.Percent >= 100 && j.shown.Percent < 100 {
		j.shown, j.shownAt = p, time.Now()
		j.notifyLocked()
	}
}

func (s *Service) finish(j *job, res Result) {
	s.setStage(j, StageUpload, "")
	s.end(j, statusDone, res, func(w Watcher) { w.Done(res) })
}

func (s *Service) fail(j *job, err error) {
	s.logger.Error("clip job failed", slog.String("job", j.id), slog.Any("error", err))
	msg := userMessage(err)
	s.end(j, statusFailed, Result{}, func(w Watcher) { w.Fail(msg) })
}

func (s *Service) end(j *job, status jobStatus, res Result, last func(w Watcher)) {
	s.mu.Lock()
	j.status, j.result, j.finishedAt = status, res, time.Now()
	watchers := j.watchers
	j.watchers = nil
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, w := range watchers {
		wg.Go(func() {
			w.close()
			last(w.Watcher)
		})
	}
	wg.Wait()
}

func (r Result) onDisk() bool {
	for _, m := range r.Media {
		if _, err := os.Stat(m.Path); err != nil {
			return false
		}
	}
	return len(r.Media) > 0
}
