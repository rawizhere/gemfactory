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

// Stage is the step a job is at; empty until the job is queued.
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

// ProgressUpdate is how far the current stage got.
type ProgressUpdate struct {
	Percent int
	Speed   string // e.g. "4.12MiB/s" or "2.45x"
	ETA     string // e.g. "00:03"
	Size    string // e.g. "25.40MiB"
}

// JobState is everything a status card shows about a job.
type JobState struct {
	Stage       Stage
	Detail      string         // subtitle language, or the translation target and provider
	Progress    ProgressUpdate // zero until the current stage reports progress
	Title       string
	Hashtags    []string
	Translation string // provider that translated the subtitles or caption
}

// Result is a finished job's output.
type Result struct {
	Media   []PostMedia
	Caption string
	Post    bool // an Instagram/X post, sent as an album

	TranslationFailed bool // Caption stayed in the original language
}

// Watcher follows one submitted request. Its calls never overlap; Update gets the latest state, and the last call is either Done or Fail.
type Watcher interface {
	Update(state JobState)
	Done(res Result)
	Fail(message string)
}

// watching passes states to one watcher from its own goroutine, so a slow chat holds up neither the job nor other chats.
type watching struct {
	Watcher
	latest  chan JobState // holds at most one state, the newest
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

// show replaces the state still waiting to be shown; Service.mu must be held.
func (w *watching) show(st JobState) {
	select {
	case <-w.latest:
	default:
	}
	w.latest <- st
}

// close returns when the last update is shown; no show may follow.
func (w *watching) close() {
	close(w.latest)
	<-w.stopped
}

// job is one distinct request; repeats of a running request watch the same job.
type job struct {
	id      string
	videoID string
	req     ClipRequest

	// Guarded by Service.mu.
	status     jobStatus
	state      JobState
	watchers   []*watching
	shown      ProgressUpdate // last progress sent to the watchers
	shownAt    time.Time
	result     Result
	finishedAt time.Time
}

// notify shows the current state to every watcher; Service.mu must be held.
func (j *job) notify() {
	for _, w := range j.watchers {
		w.show(j.state)
	}
}

// update changes the job's state under Service.mu and shows it to every watcher.
func (s *Service) update(j *job, change func(st *JobState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&j.state)
	j.notify()
}

func (s *Service) setStage(j *job, stage Stage, detail string) {
	s.update(j, func(st *JobState) {
		st.Stage, st.Detail, st.Progress = stage, detail, ProgressUpdate{}
		j.shown, j.shownAt = ProgressUpdate{}, time.Time{}
	})
}

// reportProgress stores every update but shows one only as the first of a stage, at 100%, or 1.5 s after the last one if it changed.
func (s *Service) reportProgress(j *job, p ProgressUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.state.Progress = p
	if j.shownAt.IsZero() ||
		time.Since(j.shownAt) >= 1500*time.Millisecond &&
			(max(p.Percent-j.shown.Percent, j.shown.Percent-p.Percent) >= 5 || p.Speed != j.shown.Speed) ||
		p.Percent >= 100 && j.shown.Percent < 100 {
		j.shown, j.shownAt = p, time.Now()
		j.notify()
	}
}

// finish marks the job done and hands the result to every watcher; it returns when all uploads are over.
func (s *Service) finish(j *job, res Result) {
	s.setStage(j, StageUpload, "")
	s.end(j, statusDone, res, func(w Watcher) { w.Done(res) })
}

func (s *Service) fail(j *job, err error) {
	s.logger.Error("clip job failed", slog.String("job", j.id), slog.Any("error", err))
	msg := userMessage(err)
	s.end(j, statusFailed, Result{}, func(w Watcher) { w.Fail(msg) })
}

// end stores the outcome and calls last for every watcher at once, each after its own updates.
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

// onDisk reports whether every file of the result still exists.
func (r Result) onDisk() bool {
	for _, m := range r.Media {
		if _, err := os.Stat(m.Path); err != nil {
			return false
		}
	}
	return len(r.Media) > 0
}
