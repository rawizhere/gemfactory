package handlers

import (
	"context"
	"fmt"
	"testing"

	"github.com/mymmrac/telego"
	"github.com/stretchr/testify/require"

	"gemfactory/internal/service"
	"gemfactory/internal/settings"
)

func TestRenderReleasesWidgetWithinLimit(t *testing.T) {
	items := make([]widgetItem, 25)
	for i := range items {
		items[i] = widgetItem{
			Meta:   fmt.Sprintf("%02d.03", (i%28)+1),
			Name:   fmt.Sprintf("Artist %d & <Co>", i+1),
			Detail: fmt.Sprintf("Mini Album %d · Title Track %d", i+1, i+1),
			YT:     fmt.Sprintf("https://youtu.be/vid%08d", i),
			SP:     fmt.Sprintf("https://open.spotify.com/album/alb%08d", i),
		}
	}

	htmlStr, err := renderReleasesWidget(releasesWidgetData{
		Title: "Releases for March 2026",
		Count: len(items),
		Items: items,
	})
	require.NoError(t, err)
	require.LessOrEqual(t, len(htmlStr), widgetMaxHTMLBytes)
	require.LessOrEqual(t, zlibCompressedLen([]byte(htmlStr)), widgetMaxZlibBytes)
	require.Contains(t, htmlStr, `id="q"`)
	require.Contains(t, htmlStr, "--tg-theme-bg-color")
	require.Contains(t, htmlStr, "--tg-theme-button-text-color")
	require.NotContains(t, htmlStr, "<Co>")
	require.Contains(t, htmlStr, "&lt;Co&gt;")
}

func TestRenderReleasesWidgetExceedsZlibLimit(t *testing.T) {
	items := make([]widgetItem, 200)
	for i := range items {
		items[i] = widgetItem{
			Meta:   fmt.Sprintf("%02d.03", (i%28)+1),
			Name:   fmt.Sprintf("UniqueArtistName_%03d_%x", i, i*7919),
			Detail: fmt.Sprintf("AlbumTitle_%03d_%x · Track_%x", i, i*104729, i*3571),
			YT:     fmt.Sprintf("https://youtu.be/%011x", i*999983+12345),
			SP:     fmt.Sprintf("https://open.spotify.com/track/%016x", i*654321+98765),
		}
	}

	_, err := renderReleasesWidget(releasesWidgetData{
		Title: "Releases for March 2026",
		Count: len(items),
		Items: items,
	})
	require.Error(t, err)
}

func TestSendReleasesWidgetGuards(t *testing.T) {
	ctx := context.Background()
	h := &UserHandlers{
		BaseHandler: &BaseHandler{
			Services: &service.Services{Settings: settings.New(nil)},
		},
	}
	data := releasesWidgetData{Title: "Tracked Artists", Count: 1, Items: []widgetItem{{Meta: "F", Name: "TWICE"}}}

	t.Setenv("WIDGET_RELEASES_ENABLED", "false")
	private := telego.Chat{ID: 1, Type: telego.ChatTypePrivate}
	require.False(t, h.sendReleasesWidget(ctx, private, data, nil))

	t.Setenv("WIDGET_RELEASES_ENABLED", "true")
	group := telego.Chat{ID: -100, Type: telego.ChatTypeSupergroup}
	require.False(t, h.sendReleasesWidget(ctx, group, data, nil))
}

func TestWidgetData(t *testing.T) {
	releases := releasesWidget(service.ReleaseList{Title: "Releases for March 2026", Lines: []service.ReleaseLine{
		{Date: "02.03", Artist: "aespa & Friends", Detail: "Pre-release | Dirty Work", MV: "https://youtu.be/abc", Spotify: "https://open.spotify.com/track/xyz"},
	}})
	require.Equal(t, releasesWidgetData{Title: "Releases for March 2026", Count: 1, Items: []widgetItem{{
		Meta: "02.03", Name: "aespa & Friends", Detail: "Pre-release · Dirty Work",
		YT: "https://youtu.be/abc", SP: "https://open.spotify.com/track/xyz",
	}}}, releases)

	artists := artistsWidget(service.ArtistList{Female: []string{"IVE"}, Male: []string{"A & B"}})
	require.Equal(t, releasesWidgetData{Title: "Tracked Artists", Count: 2, Items: []widgetItem{
		{Meta: "F", Name: "IVE"}, {Meta: "M", Name: "A & B"},
	}}, artists)
}
