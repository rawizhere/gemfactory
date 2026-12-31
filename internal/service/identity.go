package service

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gemfactory/internal/model"
)

func isDuplicateOf(row, other *model.Release) bool {
	if !row.Date.Equal(other.Date) {
		return false
	}
	if sameText(row.AlbumName, other.AlbumName) || sameTitle(row, other) {
		return true
	}
	return row.AlbumName == "" &&
		(samePost(row, other) || sameText(row.Title, other.AlbumName) || sameText(row.TitleTrack, other.TitleTrack))
}

// sameTitle ignores event labels such as "MV Release", which two albums can share.
func sameTitle(a, b *model.Release) bool {
	return sameText(a.Title, b.Title) &&
		(a.AlbumName == "" || b.AlbumName == "" || sameText(a.Title, a.AlbumName) || sameText(a.Title, b.AlbumName))
}

func isPlaceholderFor(release, full *model.Release) bool {
	short, long := strings.ToLower(strings.TrimSpace(release.AlbumName)), strings.ToLower(strings.TrimSpace(full.AlbumName))
	rest, ok := strings.CutPrefix(long, short)
	if !ok || short == "" || rest == "" || !release.Date.Equal(full.Date) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(rest)
	return !unicode.IsLetter(next) && !unicode.IsDigit(next)
}

func samePost(a, b *model.Release) bool {
	return a.SourceURL != "" && a.SourceURL == b.SourceURL
}

func otherPost(a, b *model.Release) bool {
	return a.SourceURL != "" && b.SourceURL != "" && a.SourceURL != b.SourceURL
}

func sameText(a, b string) bool {
	return a != "" && strings.EqualFold(a, b)
}

func mergedFields(r *model.Release) []*string {
	return []*string{&r.Title, &r.AlbumName, &r.TitleTrack, &r.MV, &r.Spotify}
}

func sameContent(a, b *model.Release) bool {
	bf := mergedFields(b)
	for i, f := range mergedFields(a) {
		if *f != *bf[i] {
			return false
		}
	}
	return a.DisplayArtist == b.DisplayArtist && a.SourceURL == b.SourceURL
}

func fillEmpty(dst, src *model.Release) {
	from := mergedFields(src)
	for i, f := range mergedFields(dst) {
		if *f == "" {
			*f = *from[i]
		}
	}
}

func isTBA(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "tba" || strings.HasPrefix(low, "to be announced")
}

func dropPlaceholders(r *model.Release) {
	for _, f := range mergedFields(r) {
		if *f == "N/A" {
			*f = ""
		}
	}
	if isTBA(r.TitleTrack) {
		r.TitleTrack = ""
	}
}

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

var staticAliases = map[string]string{
	"tomorrow x together": "txt",
	"ichillin j":          "ichillin'",
	"ichillin' j":         "ichillin'",
}

var collabSplitter = regexp.MustCompile(`(?i)\s+(?:x|feat\.?|ft\.?|with|&)\s+|[,/]`)

func canonicalName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if alias, ok := staticAliases[name]; ok {
		return alias
	}
	return name
}

func normalizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r >= 0x0400 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type artistIndex struct {
	exact map[string]*model.Artist
	norm  map[string]*model.Artist
}

func newArtistIndex(artists []model.Artist) artistIndex {
	aliased := func(a *model.Artist) int {
		if canonicalName(a.Name) == strings.ToLower(strings.TrimSpace(a.Name)) {
			return 0
		}
		return 1
	}
	sorted := make([]*model.Artist, 0, len(artists))
	for i := range artists {
		sorted = append(sorted, &artists[i])
	}
	slices.SortStableFunc(sorted, func(a, b *model.Artist) int {
		return cmp.Or(cmp.Compare(aliased(a), aliased(b)), cmp.Compare(a.ArtistID, b.ArtistID))
	})

	idx := artistIndex{exact: make(map[string]*model.Artist, len(artists)), norm: make(map[string]*model.Artist, len(artists))}
	addFirst := func(m map[string]*model.Artist, key string, a *model.Artist) {
		if _, taken := m[key]; key != "" && !taken {
			m[key] = a
		}
	}
	for _, a := range sorted {
		key := canonicalName(a.Name)
		addFirst(idx.exact, key, a)
		addFirst(idx.norm, normalizeName(key), a)
	}
	return idx
}

func (idx artistIndex) lookup(name string) *model.Artist {
	key := canonicalName(name)
	if a := idx.exact[key]; a != nil {
		return a
	}
	return idx.norm[normalizeName(key)]
}

func (idx artistIndex) variants(name string) *model.Artist {
	if a := idx.lookup(name); a != nil {
		return a
	}
	base, inner, hasParens := strings.Cut(name, "(")
	base, _, _ = strings.Cut(strings.TrimSpace(base), " -")
	if a := idx.lookup(base); a != nil {
		return a
	}
	if hasParens {
		return idx.lookup(strings.Trim(inner, ") "))
	}
	return nil
}

func (idx artistIndex) find(scrapedName string) *model.Artist {
	if a := idx.variants(scrapedName); a != nil {
		return a
	}
	if parts := collabSplitter.Split(scrapedName, -1); len(parts) > 1 {
		for _, part := range parts {
			if a := idx.variants(part); a != nil {
				return a
			}
		}
	}
	return nil
}
