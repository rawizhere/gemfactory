package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"gemfactory/internal/settings"
)

// cacheMarker marks a finished clip so repeats survive restarts.
type cacheMarker struct {
	Title       string    `json:"title,omitempty"`
	AltTitle    string    `json:"alt_title,omitempty"`
	Tags        []string  `json:"tags,omitempty"`
	Translation string    `json:"translation,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// markerPath is the sidecar path for a finished output file.
func markerPath(outputPath string) string {
	return outputPath + ".ok.json"
}

// readCacheHit returns the marker when a previously completed clip exists.
func readCacheHit(outputPath string) *cacheMarker {
	data, err := os.ReadFile(markerPath(outputPath))
	if err != nil {
		return nil
	}
	var m cacheMarker
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	// Marker without the actual file is stale.
	if st, err := os.Stat(outputPath); err != nil || st.Size() == 0 {
		return nil
	}
	return &m
}

// writeCacheMarker records a successfully produced clip.
func writeCacheMarker(outputPath string, m cacheMarker) {
	m.CreatedAt = time.Now()
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	if err := atomicWrite(markerPath(outputPath), data); err != nil {
		slog.Warn("failed to write cache marker", "path", markerPath(outputPath), "error", err)
	}
}

// StartCleanupLoop removes stale download artifacts at startup and then once per hour until ctx is done.
func (s *Service) StartCleanupLoop(ctx context.Context) {
	go func() {
		s.runCleanup(ctx)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runCleanup(ctx)
			}
		}
	}()
}

func (s *Service) runCleanup(ctx context.Context) {
	n, bytes := s.CleanupOnce(ctx)
	s.logger.Info("downloads cleanup finished",
		slog.Int("files_removed", n), slog.Int64("bytes_freed", bytes))
}

// CleanupOnce deletes download artifacts older than DOWNLOAD_RETENTION_HOURS
// (DB config overrides env, default 24h). Artifacts of active jobs are never touched.
func (s *Service) CleanupOnce(ctx context.Context) (int, int64) {
	retention := s.retentionPeriod(ctx)
	cutoff := time.Now().Add(-retention)

	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()
	protected := s.protectedVideos()
	var dirs []string
	var removed int
	var freed int64

	err := filepath.WalkDir(s.dataDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				s.logger.Warn("cleanup walk failed", "error", err)
			}
			return nil
		}
		if d.IsDir() {
			if path != s.dataDir && protected[d.Name()] {
				return filepath.SkipDir
			}
			if path != s.dataDir {
				dirs = append(dirs, path)
			}
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil {
			s.logger.Warn("cleanup stat failed", "error", statErr)
			return nil
		}
		// dataDir holds only downloader output, so any stale file (mp3, photos, .part leftovers) goes.
		if info.ModTime().After(cutoff) {
			return nil
		}
		size := info.Size()
		if rmErr := os.Remove(path); rmErr == nil {
			removed++
			freed += size
		} else {
			s.logger.Warn("cleanup remove failed", "error", rmErr)
		}
		return nil
	})
	if err != nil {
		s.logger.Warn("cleanup walk failed", slog.String("dir", s.dataDir), slog.Any("error", err))
	}

	for i := len(dirs) - 1; i >= 0; i-- {
		if err := os.Remove(dirs[i]); err != nil && !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, os.ErrNotExist) {
			s.logger.Warn("cleanup directory failed", "error", err)
		}
	}

	// Prune completed in-memory jobs to bound memory usage.
	s.mu.Lock()
	if len(s.jobs) > 100 {
		newJobs := make(map[string]*job)
		var newOrder []string
		keepStart := len(s.order) - 50
		if keepStart < 0 {
			keepStart = 0
		}
		for i, id := range s.order {
			if j, ok := s.jobs[id]; ok {
				if j.status == statusRunning || i >= keepStart {
					newJobs[id] = j
					newOrder = append(newOrder, id)
				}
			}
		}
		s.jobs = newJobs
		s.order = newOrder
	}
	s.mu.Unlock()

	return removed, freed
}

// cleanupMu prevents new leases between this snapshot and the last removal.
func (s *Service) protectedVideos() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	protected := map[string]bool{}
	for id := range s.leases {
		protected[id] = true
	}
	for _, j := range s.jobs {
		if j.status == statusRunning || j.status == statusDone && time.Since(j.finishedAt) < 5*time.Minute {
			protected[j.videoID] = true
		}
	}
	return protected
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// retentionPeriod resolves DOWNLOAD_RETENTION_HOURS with DB → env → default (24h) precedence.
func (s *Service) retentionPeriod(ctx context.Context) time.Duration {
	return time.Duration(s.cfg.Int(ctx, settings.DownloadRetentionHours)) * time.Hour
}
