package downloader

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// timedtext track URLs inside info.json expire after a few hours.
const metadataCacheTTL = time.Hour

type SubtitleTrack struct {
	Ext  string `json:"ext"`
	URL  string `json:"url"`
	Name string `json:"name"`
}

type SourceMeta struct {
	raw               []byte
	ID                string                     `json:"id"`
	Title             string                     `json:"title"`
	AltTitle          string                     `json:"alt_title"`
	Description       string                     `json:"description"`
	Tags              []string                   `json:"tags"`
	Language          string                     `json:"language"`
	Duration          float64                    `json:"duration"`
	Width             int                        `json:"width"`
	Height            int                        `json:"height"`
	Subtitles         map[string][]SubtitleTrack `json:"subtitles"`
	AutomaticCaptions map[string][]SubtitleTrack `json:"automatic_captions"`
}

func (m *SourceMeta) IsVertical() bool {
	return m != nil && m.Height > 0 && m.Height > m.Width
}

func displayTitleParts(meta *SourceMeta) (string, string) {
	if meta == nil {
		return "", ""
	}
	title := strings.TrimSpace(meta.Title)
	desc := strings.TrimSpace(meta.Description)

	// If Title is truncated with ellipsis (TikTok), take the matching first line of Description.
	cleanTitle := strings.TrimRight(title, ".… ")
	if cleanTitle != "" && desc != "" {
		firstDescLine := strings.TrimSpace(strings.SplitN(desc, "\n", 2)[0])
		if strings.HasPrefix(firstDescLine, cleanTitle) {
			title = firstDescLine
		}
	} else if title == "" && desc != "" {
		title = strings.TrimSpace(strings.SplitN(desc, "\n", 2)[0])
	}

	return title, strings.TrimSpace(meta.AltTitle)
}

// DisplayTitle returns the clean full title, preferring alt_title (English) if present.
func DisplayTitle(meta *SourceMeta) string {
	base, alt := displayTitleParts(meta)
	if alt != "" {
		return alt
	}
	return base
}

const maxTitleRunes = 200

func FormatCaption(title string, tags []string) string {
	if title == "" {
		return ""
	}
	if runes := []rune(title); len(runes) > maxTitleRunes {
		title = string(runes[:maxTitleRunes-1]) + "…"
	}
	caption := "<b>" + html.EscapeString(title) + "</b>"
	if len(tags) > 0 {
		escaped := make([]string, len(tags))
		for i, tag := range tags {
			escaped[i] = html.EscapeString(tag)
		}
		caption += "\n\n" + strings.Join(escaped, " ")
	}
	return caption
}

// CaptionHashtags returns up to five "#Tag" entries not already present in the title.
func CaptionHashtags(meta *SourceMeta) []string {
	return hashtags(meta, 5)
}

func HashtagsNotInTitle(meta *SourceMeta) []string {
	return hashtags(meta, 0)
}

func hashtags(meta *SourceMeta, limit int) []string {
	if meta == nil || len(meta.Tags) == 0 {
		return nil
	}
	var tagList []string
	titleLower := strings.ToLower(strings.TrimSpace(meta.Title))
	for _, tag := range meta.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		tagClean := strings.ReplaceAll(tag, " ", "")
		if !strings.Contains(titleLower, "#"+strings.ToLower(tagClean)) {
			tagList = append(tagList, "#"+tagClean)
			if limit > 0 && len(tagList) >= limit {
				break
			}
		}
	}
	return tagList
}

func (s *Service) infoPath(videoID string) string {
	return filepath.Join(s.workbenchDir(videoID), videoID+".info.json")
}

func (s *Service) ExtractMetadata(ctx context.Context, url, videoID, cookieFile string) (*SourceMeta, error) {
	src, err := ParseMediaURL(url)
	if err != nil {
		return nil, err
	}
	if src.ID != videoID {
		return nil, fmt.Errorf("video ID mismatch")
	}
	url = src.CanonicalURL
	metaPath := s.infoPath(videoID)
	unlock := s.lockFiles(metaPath)
	defer unlock()
	if info, err := os.Stat(metaPath); err == nil && time.Since(info.ModTime()) < metadataCacheTTL {
		if meta, err := readSourceMeta(metaPath); err == nil {
			return meta, nil
		}
	}

	s.logger.Info("metadata extraction starting", slog.String("url", url), slog.String("video_id", videoID))
	start := time.Now()
	defer func() {
		s.logger.Info("metadata extraction finished",
			slog.String("url", url),
			slog.String("video_id", videoID),
			slog.Duration("elapsed", time.Since(start)))
	}()

	dir, err := os.MkdirTemp(filepath.Dir(metaPath), ".metadata-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	base := filepath.Join(dir, "source")
	if err := s.ytdlp.writeInfo(ctx, url, base, cookieFile); err != nil {
		return nil, err
	}
	path := base + ".info.json"
	meta, err := readSourceMeta(path)
	if err != nil {
		return nil, err
	}
	return meta, os.Rename(path, metaPath)
}

func readSourceMeta(path string) (*SourceMeta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read info.json: %w", err)
	}
	var meta SourceMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parse info.json: %w", err)
	}
	if meta.ID == "" {
		return nil, fmt.Errorf("missing metadata ID")
	}
	meta.raw = data
	return &meta, nil
}
