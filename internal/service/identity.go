package service

import (
	"regexp"
	"strings"

	"gemfactory/internal/model"
)

// sameRelease reports whether row duplicates other, a row of the same artist; saving deletes such rows, so keep it narrow.
func sameRelease(row, other *model.Release) bool {
	if !row.Date.Equal(other.Date) {
		return false
	}
	otherPost := row.SourceURL != "" && other.SourceURL != "" && row.SourceURL != other.SourceURL
	return sameText(row.AlbumName, other.AlbumName) || sameText(row.Title, other.Title) || row.AlbumName == "" && !otherPost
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

// tbaRegex matches a title track that says nothing but "TBA", so "Alpha / TBA" and "Football" stay.
var tbaRegex = regexp.MustCompile(`(?i)^\W*(?:(?:tba|to be announced)\W*)+$`)

// dropPlaceholders empties "N/A" fields and unannounced title tracks, so other code only checks for "".
func dropPlaceholders(r *model.Release) {
	for _, f := range scrapedFields(r) {
		if *f == "N/A" {
			*f = ""
		}
	}
	if tbaRegex.MatchString(r.TitleTrack) {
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
