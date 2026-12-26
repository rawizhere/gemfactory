package service

import (
	"fmt"
	"gemfactory/internal/model"
	"html"
	"net/url"
	"slices"
	"strings"
)

// ReleaseLine is one release as the bot shows it, in plain text.
type ReleaseLine struct {
	Date    string // "02.01"
	Artist  string
	Detail  string // event, then the title track if it differs, joined with " | "
	MV      string
	Spotify string
}

// ReleaseList is a titled list of releases for a text message or a widget.
type ReleaseList struct {
	Title string
	Lines []ReleaseLine
}

// HTML renders the list as a Telegram message.
func (l ReleaseList) HTML() string {
	var sb strings.Builder
	sb.WriteString(html.EscapeString(l.Title) + ":\n\n")
	if len(l.Lines) == 0 {
		sb.WriteString("No releases found")
	}
	for _, line := range l.Lines {
		sb.WriteString(line.HTML() + "\n")
	}
	return sb.String()
}

// HTML renders the release as one line of a Telegram message.
func (l ReleaseLine) HTML() string {
	line := fmt.Sprintf("%s | <b>%s</b> | %s", l.Date, html.EscapeString(l.Artist), html.EscapeString(l.Detail))
	var links []string
	if l.MV != "" {
		links = append(links, fmt.Sprintf("<a href=\"%s\">YT</a>", html.EscapeString(l.MV)))
	}
	if l.Spotify != "" {
		links = append(links, fmt.Sprintf("<a href=\"%s\">SP</a>", html.EscapeString(l.Spotify)))
	}
	if len(links) > 0 {
		line += " | " + strings.Join(links, " / ")
	}
	return line
}

func newReleaseLine(release *model.Release) ReleaseLine {
	var artistName string
	if release.DisplayArtist != "" {
		artistName = release.DisplayArtist
	} else if release.Artist != nil {
		artistName = release.Artist.Name
	}

	album := cleanReleaseString(release.AlbumName)
	title := cleanReleaseString(release.Title)
	track := cleanReleaseString(release.TitleTrack)

	var mainEvent string
	isPre := strings.Contains(strings.ToLower(release.Title), "pre-release") ||
		strings.Contains(strings.ToLower(release.AlbumName), "pre-release")

	if isPre {
		if title != "" && strings.Contains(strings.ToLower(title), "pre-release") {
			mainEvent = title
		} else {
			mainEvent = "Pre-release"
			if album != "" {
				mainEvent += " | " + album
			}
		}
	} else {
		mainEvent = album
		if mainEvent == "" {
			mainEvent = title
		}
	}

	lowEvent := strings.ToLower(mainEvent)
	if lowEvent == "release date" || lowEvent == "album release" || lowEvent == "offline release" {
		mainEvent = album
	}

	detail := mainEvent
	if track != "" && !strings.EqualFold(track, mainEvent) && !strings.EqualFold(track, album) {
		detail += " | " + track
	}

	return ReleaseLine{
		Date:    release.Date.Format("02.01"),
		Artist:  artistName,
		Detail:  detail,
		MV:      release.MV,
		Spotify: release.Spotify,
	}
}

func cleanReleaseString(s string) string {
	s = strings.TrimSpace(s)

	for {
		changed := false
		pairs := [][2]string{{"“", "”"}, {"\"", "\""}, {"'", "'"}, {"[", "]"}, {"(", ")"}, {"{", "}"}}
		for _, p := range pairs {
			if len(s) >= len(p[0])+len(p[1]) && strings.HasPrefix(s, p[0]) && strings.HasSuffix(s, p[1]) {
				s = strings.TrimSpace(s[len(p[0]) : len(s)-len(p[1])])
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	low := strings.ToLower(s)
	if strings.HasPrefix(low, "pre-release") {
		sub := strings.TrimSpace(s[len("pre-release"):])
		sub = strings.Trim(sub, " -–—:\"“”‘’")
		if sub != "" {
			return "Pre-release “" + sub + "”"
		}
		return "Pre-release"
	}

	separators := []string{" – ", " — ", " - "}
	for _, sep := range separators {
		if parts := strings.SplitN(s, sep, 2); len(parts) == 2 {
			p1 := strings.ToLower(parts[0])
			if strings.Contains(p1, "album") || strings.Contains(p1, "single") ||
				strings.Contains(p1, "ep") || strings.Contains(p1, "digital") {
				return strings.TrimSpace(parts[1])
			}
		}
	}

	return s
}

func CleanReleaseTitle(title string) string {
	title = strings.TrimSpace(title)
	title = strings.Trim(title, "{}")
	return strings.Join(strings.Fields(title), " ")
}

var (
	mvHosts      = []string{"youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be"}
	spotifyHosts = []string{"open.spotify.com"}
)

func linkTo(link string, hosts []string) string {
	link = strings.TrimSpace(link)
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || !slices.Contains(hosts, strings.ToLower(u.Host)) {
		return ""
	}
	return link
}

// CleanLink drops links to a YouTube channel, which are not a release video.
func CleanLink(link string) string {
	if link == "" {
		return ""
	}
	low := strings.ToLower(link)
	if strings.Contains(low, "youtube.com/@") ||
		strings.Contains(low, "youtube.com/channel/") ||
		strings.Contains(low, "youtube.com/user/") ||
		strings.Contains(low, "youtube.com/c/") {
		return ""
	}
	return link
}
