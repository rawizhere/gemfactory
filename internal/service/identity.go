package service

import (
	"strings"

	"gemfactory/internal/model"
)

// sameRelease reports whether row duplicates other, a row of the same artist; saving deletes such rows, so keep it narrow.
func sameRelease(row, other *model.Release) bool {
	if !row.Date.Equal(other.Date) {
		return false
	}
	return sameText(row.AlbumName, other.AlbumName) || sameText(row.Title, other.Title) || row.AlbumName == "" && !otherPost(row, other)
}

// otherPost reports whether both rows name their source page and the pages differ.
func otherPost(a, b *model.Release) bool {
	return a.SourceURL != "" && b.SourceURL != "" && a.SourceURL != b.SourceURL
}

func sameText(a, b string) bool {
	return a != "" && strings.EqualFold(a, b)
}

// scrapedFields lists the text fields merged between rows; SourceURL stays out because a unique index covers it.
func scrapedFields(r *model.Release) []*string {
	return []*string{&r.Title, &r.AlbumName, &r.TitleTrack, &r.MV, &r.Spotify}
}

// fillEmpty copies into dst the fields it lacks.
func fillEmpty(dst, src *model.Release) {
	from := scrapedFields(src)
	for i, f := range scrapedFields(dst) {
		if *f == "" {
			*f = *from[i]
		}
	}
}

// isTBA reports track names like "To Be Announced (TBA)", but not "Alpha / TBA".
func isTBA(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "tba" || strings.HasPrefix(low, "to be announced")
}

// dropPlaceholders empties "N/A" fields and unannounced title tracks, so other code only checks for "".
func dropPlaceholders(r *model.Release) {
	for _, f := range scrapedFields(r) {
		if *f == "N/A" {
			*f = ""
		}
	}
	if isTBA(r.TitleTrack) {
		r.TitleTrack = ""
	}
}

// releaseLines renders stored rows; rows with the same artist, date and album (or title, without an album) share a line.
func releaseLines(rows []model.Release) []ReleaseLine {
	type key struct {
		artistID           int
		artist, date, name string
	}
	seen := make(map[key]*model.Release)
	var kept []*model.Release
	for i := range rows {
		r := &rows[i]
		dropPlaceholders(r)
		k := key{artistID: r.ArtistID, date: r.Date.Format("2006-01-02"), name: strings.ToLower(cleanReleaseString(r.AlbumName))}
		if k.name == "" {
			k.name = strings.ToLower(cleanReleaseString(r.Title))
		}
		if r.Artist != nil {
			k.artistID, k.artist = 0, strings.ToLower(r.Artist.Name)
		}
		if first := seen[k]; first != nil {
			fillEmpty(first, r)
			continue
		}
		seen[k] = r
		kept = append(kept, r)
	}
	var lines []ReleaseLine
	for _, r := range kept {
		lines = append(lines, newReleaseLine(r))
	}
	return lines
}
