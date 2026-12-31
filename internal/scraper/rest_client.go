package scraper

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gemfactory/internal/model"
)

type albumTitle struct {
	Rendered string `json:"rendered"`
}

type albumContent struct {
	Rendered string `json:"rendered"`
}

type AlbumPost struct {
	Link    string       `json:"link"`
	Title   albumTitle   `json:"title"`
	Content albumContent `json:"content"`
}

const (
	albumsURL     = "https://kpopofficial.com/wp-json/wp/v2/album"
	albumsPerPage = 100
	maxPageBytes  = 64 << 20
)

// AlbumPages yields the posts published after the given time one page at a time, so only one page is in memory.
// An error ends the sequence.
func (c *HTTPClient) AlbumPages(ctx context.Context, after time.Time) iter.Seq2[[]AlbumPost, error] {
	return func(yield func([]AlbumPost, error) bool) {
		// WordPress.com edge cache answers a repeated URL with a stale copy, a per-run param forces a fresh one
		bust := strconv.FormatInt(time.Now().Unix(), 10)
		for page := 1; ; page++ {
			posts, last, err := c.albumPage(ctx, after, page, bust)
			if err != nil {
				yield(nil, err)
				return
			}
			if len(posts) > 0 && !yield(posts, nil) || last {
				return
			}
		}
	}
}

func (c *HTTPClient) albumPage(ctx context.Context, after time.Time, page int, bust string) (posts []AlbumPost, last bool, err error) {
	q := url.Values{}
	q.Set("per_page", strconv.Itoa(albumsPerPage))
	q.Set("page", strconv.Itoa(page))
	if !after.IsZero() {
		q.Set("after", after.Format(time.RFC3339))
	}
	q.Set("_fields", "link,title,content")
	q.Set("_", bust)

	resp, err := c.doRequest(ctx, albumsURL+"?"+q.Encode())
	if err != nil {
		return nil, false, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		var wpErr struct {
			Code string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&wpErr)
		if resp.StatusCode == http.StatusBadRequest && wpErr.Code == "rest_post_invalid_page_number" {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("unexpected rest status code: %d %s", resp.StatusCode, wpErr.Code)
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxPageBytes)).Decode(&posts); err != nil {
		return nil, false, fmt.Errorf("failed to decode rest response: %w", err)
	}
	totalPages, _ := strconv.Atoi(resp.Header.Get("X-WP-TotalPages"))
	return posts, totalPages > 0 && page >= totalPages || len(posts) < albumsPerPage, nil
}

// Pages appear before the release date, and old releases get theirs months later, so only the start is bounded.
func monthStart(month, year string) (time.Time, error) {
	m := model.MonthNumber(month)
	if m == 0 {
		return time.Time{}, fmt.Errorf("invalid month: %q", strings.TrimSpace(month))
	}
	y, err := strconv.Atoi(strings.TrimSpace(year))
	if err != nil || y <= 0 {
		return time.Time{}, fmt.Errorf("invalid year: %q", year)
	}
	return time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -60), nil
}

func yearStart(year string) (time.Time, error) {
	y, err := strconv.Atoi(strings.TrimSpace(year))
	if err != nil || y <= 0 {
		return time.Time{}, fmt.Errorf("invalid year: %q", year)
	}
	// January releases need a longer lookback
	return time.Date(y, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -90), nil
}
