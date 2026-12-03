package scraper

import (
	"context"
	"fmt"
	"iter"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"log/slog"

	"github.com/PuerkitoBio/goquery"

	"gemfactory/internal/model"
)

var dateRegex = regexp.MustCompile(`(?i)(January|February|March|April|May|June|July|August|September|October|November|December)\s+(\d{1,2}),?\s+(\d{4})`)

func (f *Fetcher) ParseMonth(ctx context.Context, month, year string) iter.Seq2[Release, error] {
	return func(yield func(Release, error) bool) {
		after, before, err := monthWindow(month, year)
		if err != nil {
			yield(Release{}, err)
			return
		}
		f.parseRESTWindow(ctx, after, before, month, year, yield)
	}
}

func (f *Fetcher) ParseYear(ctx context.Context, year string) iter.Seq2[Release, error] {
	return func(yield func(Release, error) bool) {
		after, before, err := yearWindow(year)
		if err != nil {
			yield(Release{}, err)
			return
		}
		f.parseRESTWindow(ctx, after, before, "", year, yield)
	}
}

func (f *Fetcher) parseRESTWindow(ctx context.Context, after, before time.Time, month, year string, yield func(Release, error) bool) {
	posts, err := f.httpClient.FetchAlbumsWindow(ctx, after, before)
	if err != nil {
		f.logger.Warn("REST album fetch failed", slog.Any("error", err))
		yield(Release{}, err)
		return
	}
	f.logger.Info("Fetched albums via REST",
		slog.Int("count", len(posts)),
		slog.String("month", month),
		slog.String("year", year))

	seen := make(map[string]bool)
	for _, post := range posts {
		if ctx.Err() != nil {
			return
		}
		if post.Link == "" || post.Content.Rendered == "" {
			continue
		}
		wrapped := "<h1 class=\"entry-title\">" + post.Title.Rendered + "</h1>" +
			"<div class=\"entry-content\">" + post.Content.Rendered + "</div>"
		doc, docErr := goquery.NewDocumentFromReader(strings.NewReader(wrapped))
		if docErr != nil {
			continue
		}

		rels, _, parseErr := f.parseEventPageFromDoc(doc, post.Link)
		if parseErr != nil {
			continue
		}

		for _, r := range rels {
			if month != "" {
				if !releaseInMonth(r.Date, month, year) {
					continue
				}
			} else if year != "" {
				if !releaseInYear(r.Date, year) {
					continue
				}
			}
			key := fmt.Sprintf("%s|%s|%s|%s", r.Artist, r.Date.Format("2006-01-02"), strings.ToLower(r.AlbumName), strings.ToLower(r.Title))
			if seen[key] {
				continue
			}
			seen[key] = true

			if !yield(*r, nil) {
				return
			}
		}
	}
}

type eventRaw struct {
	Name   string
	Date   string
	IsMain bool
}

func (f *Fetcher) parseEventPageFromDoc(doc *goquery.Document, url string) ([]*Release, []string, error) {
	pageTitle := strings.TrimSpace(doc.Find("h1.entry-title, .post-title, h1").First().Text())
	defaultArtist, defaultAlbum := splitTitle(pageTitle)

	var metaArtist, metaAlbum, metaTrack string
	metaArtist = defaultArtist
	metaAlbum = defaultAlbum

	var events []eventRaw
	var subLinks []string

	// GreenShift layout pairs a gspb_text key with a gspb_meta_value in a sibling container.
	var gspbDate, gspbPre string
	var gspbExtras []eventRaw
	doc.Find("div.gspb_text").Each(func(i int, s *goquery.Selection) {
		key := strings.Join(strings.Fields(s.Text()), " ")
		if findDateInString(key) != "" {
			return
		}
		lowKey := strings.ToLower(key)
		outer := s.Parent().Parent()
		val := ""
		if outer.Length() > 0 {
			val = strings.Join(strings.Fields(outer.Find("span.gspb_meta_value").First().Text()), " ")
		}
		switch lowKey {
		case "artist":
			if val != "" {
				metaArtist = val
			}
		case "album":
			if val != "" {
				metaAlbum = strings.Trim(val, " “\"”'[]")
			}
			for _, ex := range parseGspbDateLines(outer, s) {
				if ex.IsMain {
					gspbExtras = append(gspbExtras, ex)
				}
			}
		case "title track", "title":
			if val != "" {
				metaTrack = trackName(val)
			}
		case "tracklist":
			// value is "Title", "Pre-release", or "Pre-release Title", a dash, then the quoted song name
			kind, name, _ := strings.Cut(val, "–")
			lowKind := strings.ToLower(kind)
			t := trackName(name)
			if strings.HasPrefix(lowKind, "pre-release") {
				gspbPre = t
				if strings.Contains(lowKind, "title") {
					metaTrack = t
				}
			} else {
				metaTrack = t
			}
		default:
			if len(val) <= 80 && (strings.Contains(lowKey, "release") || strings.Contains(lowKey, "date")) {
				if d := findDateInString(val); d != "" {
					gspbDate = d
				}
				gspbExtras = append(gspbExtras, parseGspbDateLines(outer, s)...)
			}
		}
	})

	doc.Find("tr").Each(func(i int, s *goquery.Selection) {
		cells := s.Find("td")
		if cells.Length() < 2 {
			return
		}

		keyCell := cells.Eq(0).Clone()
		keyCell.Find("a").Each(func(idx int, a *goquery.Selection) {
			atxt := strings.ToLower(a.Text())
			if strings.Contains(atxt, "view") || strings.Contains(atxt, "details") {
				a.Remove()
			}
		})
		key := cleanCellText(keyCell.Text())
		lowKey := strings.ToLower(key)

		valCell := cells.Eq(1).Clone()
		valCell.Find("a").Each(func(idx int, a *goquery.Selection) {
			atxt := strings.ToLower(a.Text())
			if strings.Contains(atxt, "view") || strings.Contains(atxt, "details") ||
				strings.Contains(atxt, "amazon") || strings.Contains(atxt, "shop") {
				a.Remove()
			}
		})
		val := cleanCellText(valCell.Text())

		cells.Eq(1).Find("a").Each(func(j int, tag *goquery.Selection) {
			href, _ := tag.Attr("href")
			if strings.Contains(href, "/album/") {
				if strings.HasPrefix(href, "/") {
					href = "https://kpopofficial.com" + href
				}
				subLinks = append(subLinks, cleanAlbumURL(href))
			}
		})

		switch lowKey {
		case "artist":
			metaArtist = val
		case "album":
			metaAlbum = strings.Trim(val, " “\"”'[]")
		case "title track", "title":
			metaTrack = trackName(val)
		default:
			if strings.Contains(lowKey, "buy") || strings.Contains(lowKey, "source") ||
				strings.Contains(lowKey, "tracklist") || lowKey == "price" {
				return
			}
			dateStr := findDateInString(val)
			if dateStr != "" {
				isMain := strings.Contains(lowKey, "release date") ||
					strings.Contains(lowKey, "album release") ||
					lowKey == "offline release"
				events = append(events, eventRaw{
					Name:   key,
					Date:   dateStr,
					IsMain: isMain,
				})
			}
		}
	})

	if len(events) == 0 && (gspbDate != "" || len(gspbExtras) > 0) {
		seenDates := make(map[string]bool)
		if gspbDate != "" {
			ev := eventRaw{Date: gspbDate, IsMain: true}
			if gspbPre != "" {
				ev = eventRaw{Name: "Pre-release “" + gspbPre + "”", Date: gspbDate}
			}
			events = append(events, ev)
			seenDates[gspbDate] = true
		}
		for _, ex := range gspbExtras {
			if seenDates[ex.Date] {
				continue
			}
			seenDates[ex.Date] = true
			events = append(events, ex)
		}
	}

	if isTBA(metaTrack) {
		metaTrack = ""
	}

	yt, _ := doc.Find("iframe[src*='youtube']").Attr("src")
	if strings.Contains(yt, "embed/") {
		id := strings.Split(yt, "embed/")[1]
		if idx := strings.Index(id, "?"); idx != -1 {
			id = id[:idx]
		}
		if id == "videoseries" {
			_, list, _ := strings.Cut(yt, "list=")
			list, _, _ = strings.Cut(list, "&")
			yt = "https://www.youtube.com/playlist?list=" + list
		} else {
			yt = "https://www.youtube.com/watch?v=" + id
		}
	}

	var sp string
	isSpotifyRelease := func(u string) bool {
		return strings.Contains(u, "/album/") || strings.Contains(u, "/track/") || strings.Contains(u, "/playlist/")
	}
	doc.Find("a[href*='open.spotify.com']").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if href, _ := s.Attr("href"); isSpotifyRelease(href) {
			sp = href
			return false
		}
		return true
	})
	if sp == "" {
		doc.Find("iframe[src*='open.spotify.com']").EachWithBreak(func(_ int, s *goquery.Selection) bool {
			if src, _ := s.Attr("src"); isSpotifyRelease(src) {
				sp = strings.Replace(src, "/embed/", "/", 1)
				return false
			}
			return true
		})
	}
	if sp != "" {
		sp, _, _ = strings.Cut(sp, "?")
	}

	var releases []*Release
	for _, ev := range events {
		d, _ := time.Parse("January 2, 2006", ev.Date)
		title := ev.Name
		if ev.IsMain || title == "" {
			title = metaAlbum
		}
		if strings.TrimSpace(title) == "" {
			continue
		}
		releases = append(releases, &Release{
			Artist:     cleanArtistName(metaArtist),
			AlbumName:  metaAlbum,
			Title:      title,
			TitleTrack: metaTrack,
			Date:       d,
			MV:         yt,
			Spotify:    sp,
			SourceURL:  url,
		})
	}
	if len(releases) == 0 && strings.TrimSpace(metaAlbum) != "" {
		if ds := findDateInString(doc.Find(".entry-content").Text()); ds != "" {
			d, _ := time.Parse("January 2, 2006", ds)
			releases = append(releases, &Release{
				Artist:     cleanArtistName(metaArtist),
				AlbumName:  metaAlbum,
				Title:      metaAlbum,
				TitleTrack: metaTrack,
				Date:       d,
				MV:         yt,
				Spotify:    sp,
				SourceURL:  url,
			})
		}
	}

	doc.Find(".entry-content a, .post a, .post-inner a, .wp-block-post-template a, .gspbgrid_item_link").Each(func(j int, tag *goquery.Selection) {
		href, _ := tag.Attr("href")
		if strings.Contains(href, "/album/") {
			href = cleanAlbumURL(href)
			if strings.HasPrefix(href, "/") {
				href = "https://kpopofficial.com" + href
			}
			if normalizeURL(href) != normalizeURL(url) {
				subLinks = append(subLinks, href)
			}
		}
	})

	return releases, uniqueStrings(subLinks), nil
}

func releaseInMonth(d time.Time, month, year string) bool {
	if d.IsZero() {
		return false
	}
	m := model.MonthNumber(month)
	if m == 0 {
		return true
	}
	if int(d.Month()) != m {
		return false
	}
	if y, err := strconv.Atoi(strings.TrimSpace(year)); err == nil && y > 0 {
		return d.Year() == y
	}
	return true
}

func releaseInYear(d time.Time, year string) bool {
	if d.IsZero() {
		return false
	}
	if y, err := strconv.Atoi(strings.TrimSpace(year)); err == nil && y > 0 {
		return d.Year() == y
	}
	return true
}

func normalizeURL(u string) string {
	u = cleanAlbumURL(u)
	u = strings.TrimSuffix(u, "/")
	return strings.ToLower(u)
}

func cleanAlbumURL(u string) string {
	if idx := strings.IndexAny(u, "?#"); idx != -1 {
		u = u[:idx]
	}
	return u
}

func uniqueStrings(in []string) []string {
	m := make(map[string]bool)
	var out []string
	for _, s := range in {
		normalized := normalizeURL(s)
		if !m[normalized] {
			m[normalized] = true
			out = append(out, s)
		}
	}
	return out
}

// cleanCellText drops link leftovers like empty parens and collapses whitespace.
func cleanCellText(s string) string {
	s = strings.ReplaceAll(s, "( )", "")
	s = strings.ReplaceAll(s, "()", "")
	return strings.Join(strings.Fields(s), " ")
}

// isTBA reports placeholder track names like "To Be Announced (TBA)".
func isTBA(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	return low == "tba" || strings.HasPrefix(low, "to be announced")
}

// trackName splits titles on curly quotes, so “A”, “B” becomes "A / B".
func trackName(s string) string {
	var names []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '“' || r == '”' }) {
		part = strings.Trim(part, " \"'[]")
		if strings.Trim(part, ",/&") != "" {
			names = append(names, part)
		}
	}
	return strings.Join(names, " / ")
}

var titleDashSplit = regexp.MustCompile(`\s+[–—-]\s+`)

// titleYearSuffix matches the " (2026)" marker the site appends to post titles.
var titleYearSuffix = regexp.MustCompile(`\s*\((?:19|20)\d{2}\)$`)

func splitTitle(in string) (string, string) {
	p := titleDashSplit.Split(in, 2)
	if len(p) == 2 {
		return strings.TrimSpace(titleYearSuffix.ReplaceAllString(p[0], "")), strings.TrimSpace(titleYearSuffix.ReplaceAllString(p[1], ""))
	}
	return strings.TrimSpace(titleYearSuffix.ReplaceAllString(in, "")), ""
}

func findDateInString(t string) string {
	t = strings.ReplaceAll(t, "\u00a0", " ")
	m := dateRegex.FindStringSubmatch(t)
	if len(m) == 4 {
		month := strings.ToUpper(m[1][:1]) + strings.ToLower(m[1][1:])
		return fmt.Sprintf("%s %s, %s", month, m[2], m[3])
	}
	return ""
}

// parseGspbDateLines extracts dated sub-events from sibling gspb_text blocks split on <br> or newlines.
func parseGspbDateLines(outer, keySel *goquery.Selection) []eventRaw {
	if outer.Length() == 0 {
		return nil
	}
	var out []eventRaw
	outer.Find("div.gspb_text").Each(func(_ int, el *goquery.Selection) {
		if el.Get(0) == keySel.Get(0) {
			return
		}
		clone := el.Clone()
		clone.Find("br").ReplaceWithHtml("\n")
		var pending string
		lastUnnamed := -1
		for raw := range strings.SplitSeq(clone.Text(), "\n") {
			line := strings.Join(strings.Fields(raw), " ")
			if line == "" {
				continue
			}
			if d := findDateInString(line); d != "" {
				loc := dateRegex.FindStringIndex(line)
				label := strings.Trim(line[:loc[0]], " \t:·-–—")
				if label == "" {
					for _, sep := range []string{": ", "–"} {
						if _, rhs, ok := strings.Cut(line[loc[1]:], sep); ok {
							if s := strings.TrimSpace(rhs); s != "" {
								label = s
								break
							}
						}
					}
				}
				if label == "" {
					label = pending
				}
				pending = ""
				isMain := strings.Contains(strings.ToLower(label), "album release")
				out = append(out, eventRaw{Name: label, Date: d, IsMain: isMain})
				if label == "" {
					lastUnnamed = len(out) - 1
				} else {
					lastUnnamed = -1
				}
				continue
			}
			label := strings.Trim(line, " \t:·-–—")
			if label == "" {
				continue
			}
			if lastUnnamed >= 0 {
				out[lastUnnamed].Name = label
				out[lastUnnamed].IsMain = strings.Contains(strings.ToLower(label), "album release")
				lastUnnamed = -1
			} else {
				pending = label
			}
		}
	})
	return out
}

func cleanArtistName(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '’' || c == '‘':
			b.WriteByte('\'')
		case unicode.Is(unicode.Cf, c) || unicode.IsControl(c) || unicode.IsSymbol(c):
		default:
			b.WriteRune(c)
		}
	}
	return strings.TrimSpace(b.String())
}
