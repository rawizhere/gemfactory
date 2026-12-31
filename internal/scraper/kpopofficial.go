package scraper

import (
	"context"
	"fmt"
	"iter"
	"regexp"
	"slices"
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
		after, err := monthStart(month, year)
		if err != nil {
			yield(Release{}, err)
			return
		}
		f.parseSince(ctx, after, month, year, yield)
	}
}

func (f *Fetcher) ParseYear(ctx context.Context, year string) iter.Seq2[Release, error] {
	return func(yield func(Release, error) bool) {
		after, err := yearStart(year)
		if err != nil {
			yield(Release{}, err)
			return
		}
		f.parseSince(ctx, after, "", year, yield)
	}
}

func (f *Fetcher) parseSince(ctx context.Context, after time.Time, month, year string, yield func(Release, error) bool) {
	total := 0
	for posts, err := range f.httpClient.AlbumPages(ctx, after) {
		if err != nil {
			f.logger.Warn("REST album fetch failed", slog.Any("error", err))
			yield(Release{}, err)
			return
		}
		total += len(posts)
		for _, post := range posts {
			if err := ctx.Err(); err != nil {
				yield(Release{}, err)
				return
			}
			for _, r := range parsePost(post) {
				if !inPeriod(r.Date, month, year) {
					continue
				}
				if !yield(*r, nil) {
					return
				}
			}
		}
	}
	f.logger.Info("Fetched albums via REST",
		slog.Int("count", total),
		slog.String("month", month),
		slog.String("year", year))
}

func parsePost(post AlbumPost) []*Release {
	if post.Link == "" || post.Content.Rendered == "" {
		return nil
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader("<h1 class=\"entry-title\">" + post.Title.Rendered + "</h1>" +
		"<div class=\"entry-content\">" + post.Content.Rendered + "</div>"))
	if err != nil {
		return nil
	}
	return parseEventPageFromDoc(doc, post.Link)
}

type eventRaw struct {
	Name   string
	Date   string
	IsMain bool
}

func parseEventPageFromDoc(doc *goquery.Document, url string) []*Release {
	pageTitle := strings.TrimSpace(doc.Find("h1.entry-title, .post-title, h1").First().Text())
	metaArtist, metaAlbum := splitTitle(pageTitle)
	var metaTrack string

	var events []eventRaw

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
		val := strings.Join(strings.Fields(outer.Find("span.gspb_meta_value").First().Text()), " ")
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

		key := textWithoutLinks(cells.Eq(0), "view", "details")
		lowKey := strings.ToLower(key)
		val := textWithoutLinks(cells.Eq(1), "view", "details", "amazon", "shop")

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

	spotify := func(selector, attr string) (link string) {
		doc.Find(selector).EachWithBreak(func(_ int, s *goquery.Selection) bool {
			if u := s.AttrOr(attr, ""); strings.Contains(u, "/album/") || strings.Contains(u, "/track/") || strings.Contains(u, "/playlist/") {
				link = u
			}
			return link == ""
		})
		return link
	}
	sp := spotify("a[href*='open.spotify.com']", "href")
	if sp == "" {
		sp = strings.Replace(spotify("iframe[src*='open.spotify.com']", "src"), "/embed/", "/", 1)
	}
	sp, _, _ = strings.Cut(sp, "?")

	var releases []*Release
	add := func(title, date string) {
		d, _ := time.Parse("January 2, 2006", date)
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
	for _, ev := range events {
		title := ev.Name
		if ev.IsMain || title == "" {
			title = metaAlbum
		}
		if strings.TrimSpace(title) != "" {
			add(title, ev.Date)
		}
	}
	if len(releases) == 0 && strings.TrimSpace(metaAlbum) != "" {
		if ds := findDateInString(doc.Find(".entry-content").Text()); ds != "" {
			add(metaAlbum, ds)
		}
	}

	return releases
}

// inPeriod reports whether d falls in the year, and in the month unless that is empty.
func inPeriod(d time.Time, month, year string) bool {
	y, _ := strconv.Atoi(strings.TrimSpace(year))
	return !d.IsZero() && d.Year() == y && (month == "" || int(d.Month()) == model.MonthNumber(month))
}

// textWithoutLinks returns the cell text without the links whose label holds one of the words.
func textWithoutLinks(cell *goquery.Selection, words ...string) string {
	clone := cell.Clone()
	clone.Find("a").FilterFunction(func(_ int, a *goquery.Selection) bool {
		label := strings.ToLower(a.Text())
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(label, w) })
	}).Remove()
	return cleanCellText(clone.Text())
}

// cleanCellText drops link leftovers like empty parens and collapses whitespace.
func cleanCellText(s string) string {
	s = strings.ReplaceAll(s, "( )", "")
	s = strings.ReplaceAll(s, "()", "")
	return strings.Join(strings.Fields(s), " ")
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
