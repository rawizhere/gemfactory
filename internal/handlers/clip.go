package handlers

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"log/slog"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoutil"

	"gemfactory/internal/downloader"
	"gemfactory/internal/format"
	"gemfactory/internal/settings"
	"gemfactory/internal/telegram"
)

//go:embed widgets/progress.html
var progressWidgetHTML string

//go:embed widgets/clip.html
var clipWidgetHTML string

const (
	maxWidgetDataBytes  = 1024
	maxWidgetQueryBytes = 64
	maxPendingWidgets   = 500

	// uploadTimeout bounds one result upload, which runs while the job holds its download slot.
	uploadTimeout = 10 * time.Minute
)

type pendingClipWidget struct {
	url          string
	replyToMsgID int
}

type ClipHandlers struct {
	*BaseHandler
	downloads *downloader.Service
	user      *UserHandlers

	clipMu      sync.Mutex
	clipWidgets map[[2]int64]pendingClipWidget
}

func NewClipHandlers(base *BaseHandler, downloads *downloader.Service, user *UserHandlers) *ClipHandlers {
	return &ClipHandlers{BaseHandler: base, downloads: downloads, user: user}
}

func (h *ClipHandlers) Clip(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, false, false, false)
}

func (h *ClipHandlers) Gif(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, true, false, false)
}

func (h *ClipHandlers) Subs(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, false, true, false)
}

func (h *ClipHandlers) MP3(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, false, false, true)
}

func (h *ClipHandlers) DirectLink(ctx context.Context, message *telego.Message, rawURL string) {
	if message.Chat.Type != telego.ChatTypePrivate {
		return
	}
	chatID := message.Chat.ID
	hq, noDesc, lang := downloader.ParseDirectFlags(message.Text)
	captionLang := downloader.CaptionLang(rawURL, lang)
	if noDesc {
		captionLang = ""
	}
	needsClipBuilder := captionLang == "" && h.boolSetting(ctx, settings.WidgetClipEnabled)
	if needsClipBuilder && h.sendClipWidget(ctx, chatID, rawURL, message.MessageID) {
		return
	}
	if downloader.IsDirectDownloadURL(rawURL) {
		req := downloader.ClipRequest{
			URL:    rawURL,
			Shorts: true,
			HQ:     hq,
			NoDesc: noDesc,

			CaptionLang: captionLang,
		}
		parsed := &downloader.ParsedCommand{URL: rawURL, Shorts: true, HQ: hq, NoDesc: noDesc}
		h.submitClipJob(ctx, message.Chat.Type, chatID, parsed, req, message.MessageID)
		return
	}

	hint := fmt.Sprintf("To cut a clip, specify a time interval:\n<code>/clip %s 0:10 0:30</code>\n\nOr extract the full audio track:\n<code>/mp3 %s</code>",
		html.EscapeString(rawURL), html.EscapeString(rawURL))
	_ = h.TG.SendMessage(ctx, chatID, hint)
}

func (h *ClipHandlers) Help(ctx context.Context, message *telego.Message) {
	parts := strings.Fields(message.Text)
	if len(parts) >= 2 {
		topic := strings.TrimPrefix(parts[1], "/")
		var text string
		switch topic {
		case "clip":
			text = "<b>/clip</b> — Cut video clip\n\n" +
				"<code>/clip &lt;url&gt; &lt;start&gt; &lt;end&gt; [720p] [hq]</code>\n\n" +
				"• Timecodes: <code>SS.ms</code>, <code>MM:SS</code>, <code>MM:SS.ms</code>, <code>HH:MM:SS</code>\n" +
				"• <code>720p</code> — Limit quality to 720p (smaller file size)\n" +
				"• <code>hq</code> — Quality up to 2K, max " + fmt.Sprintf("%.0f", h.maxSeconds(ctx, true)) + "s\n" +
				"• Standard quality — Up to " + fmt.Sprintf("%.0f", h.maxSeconds(ctx, false)/60) + " minutes per clip\n" +
				"• An end beyond the video length means \"to the end\"\n" +
				"• Direct links: Send YouTube Shorts, TikTok, Instagram or X posts directly without commands\n" +
				"• X posts: Add <code>ru</code> or <code>en</code> after the link to translate the caption, e.g. <code>https://x.com/user/status/123 en</code>\n" +
				"Example: <code>/clip https://youtu.be/X56FLo6qslE 0:26 0:32 720p</code>"
		case "gif":
			text = "<b>/gif</b> — Cut clip without audio\n\n" +
				"<code>/gif &lt;url&gt; &lt;start&gt; &lt;end&gt; [720p] [hq]</code>\n\n" +
				"Same as /clip, but the audio track is removed.\n" +
				"Example: <code>/gif https://youtu.be/dQw4w9WgXcQ 0:43 0:48</code>"
		case "subs":
			text = "<b>/subs</b> — Cut clip with burned-in subtitles\n\n" +
				"<code>/subs &lt;url&gt; &lt;start&gt; &lt;end&gt; [...] [lang] [720p] [hq] [nollm]</code>\n\n" +
				"• Multiple timecode pairs produce multiple clips in one command\n" +
				"• Default language is en; auto-translated if not available\n" +
				"• <code>720p</code> — Limit quality to 720p (smaller file size)\n" +
				"• <code>nollm</code> — YouTube auto-translate, skipping AI providers\n" +
				"Example: <code>/subs https://youtu.be/r0u5URS3VXE 4:00 4:01 4:02 4:04 ru 720p nollm</code>"
		case "mp3":
			text = "<b>/mp3</b> — Extract audio track from video\n\n" +
				"<code>/mp3 &lt;url&gt; [start] [end]</code>\n\n" +
				"• Extracts high-quality MP3 (192 kbps)\n" +
				"• Without timecodes you get the full track\n" +
				"Example: <code>/mp3 https://youtu.be/dQw4w9WgXcQ 0:43 1:15</code>"
		default:
			h.user.Help(ctx, message)
			return
		}
		_ = h.TG.SendMessage(ctx, message.Chat.ID, text)
		return
	}
	h.user.Help(ctx, message)
}

func (h *ClipHandlers) maxSeconds(ctx context.Context, hq bool) float64 {
	return h.downloads.MaxSegmentDurationSeconds(ctx, hq)
}

func (h *ClipHandlers) handleClipCommand(ctx context.Context, message *telego.Message, gif, subs, audioOnly bool) {
	if message.Chat.Type != "private" {
		return
	}
	chatID := message.Chat.ID

	args := strings.Fields(message.Text)[1:]
	if len(args) == 1 && h.boolSetting(ctx, settings.WidgetClipEnabled) {
		if u := downloader.ExtractFirstURL(args[0]); u != "" && h.sendClipWidget(ctx, chatID, u, message.MessageID) {
			return
		}
	}
	parse := downloader.ParseClipArgs
	if audioOnly {
		parse = downloader.ParseAudioArgs
	}
	parsed, err := parse(args)
	if err != nil {
		_ = h.TG.SendMessage(ctx, chatID, "Error: "+html.EscapeString(err.Error()))
		return
	}
	if h.tooManyClips(ctx, chatID, len(parsed.Intervals)) {
		return
	}
	h.submitParsed(ctx, message, parsed, gif, subs, audioOnly)
}

// tooManyClips tells the user when one message asks for more clips than CLIP_MAX_INTERVALS.
func (h *ClipHandlers) tooManyClips(ctx context.Context, chatID int64, n int) bool {
	limit := h.Services.Settings.Int(ctx, settings.ClipMaxIntervals)
	if n <= limit {
		return false
	}
	_ = h.TG.SendMessage(ctx, chatID, fmt.Sprintf("Error: %d clips requested, maximum is %d per message", n, limit))
	return true
}

// Implicit handles command-less messages detected as implicit clip/subs requests.
func (h *ClipHandlers) Implicit(ctx context.Context, message *telego.Message) {
	if message.Chat.Type != "private" {
		return
	}
	cmds := downloader.DetectImplicitClips(message.Text)
	if cmds == nil {
		h.DirectLink(ctx, message, downloader.ExtractFirstURL(message.Text))
		return
	}
	total := 0
	for _, parsed := range cmds {
		total += len(parsed.Intervals)
	}
	if h.tooManyClips(ctx, message.Chat.ID, total) {
		return
	}
	for _, parsed := range cmds {
		h.submitParsed(ctx, message, parsed, false, parsed.SubsLang != "", false)
	}
}

// submitParsed submits every interval of a parsed command as a clip job.
func (h *ClipHandlers) submitParsed(ctx context.Context, message *telego.Message, parsed *downloader.ParsedCommand, gif, subs, audioOnly bool) {
	chatID := message.Chat.ID

	parsed.GIF = gif
	parsed.AudioOnly = audioOnly

	for _, interval := range parsed.Intervals {
		req := downloader.ClipRequest{
			URL:       parsed.URL,
			Start:     interval.Start,
			End:       interval.End,
			Quality:   parsed.Quality,
			HQ:        parsed.HQ,
			GIF:       parsed.GIF,
			Shorts:    parsed.Shorts,
			AudioOnly: parsed.AudioOnly,
			NoDesc:    parsed.NoDesc,
			SubsLang:  "",
		}
		if subs && parsed.SubsLang != "" {
			req.SubsLang = parsed.SubsLang
		} else if subs {
			req.SubsLang = "en"
		}
		req.SubsNoLLM = subs && parsed.NoLLM

		h.submitClipJob(ctx, message.Chat.Type, chatID, parsed, req, message.MessageID)
	}
}

func (h *ClipHandlers) submitClipJob(ctx context.Context, chatType string, chatID int64, parsed *downloader.ParsedCommand, req downloader.ClipRequest, replyToMsgID int) {
	statusID, isWidget := h.sendStatus(ctx, chatType, chatID, req, replyToMsgID)
	cbs := h.newCallbacks(chatID, statusID, isWidget, parsed, req, replyToMsgID)
	if _, err := h.downloads.SubmitWithCallbacks(ctx, req, cbs); err != nil && statusID > 0 {
		h.showStatusError(chatID, statusID, isWidget, "Error: "+err.Error())
	}
}

func (h *ClipHandlers) showStatusError(chatID int64, statusID int, isWidget bool, msg string) {
	if statusID < 0 {
		return
	}
	if isWidget {
		_ = h.TG.EditMessageWidgetData(context.Background(), &telego.EditMessageWidgetDataParams{
			ChatID:    telegoutil.ID(chatID),
			MessageID: statusID,
			ChatData:  encodeProgressData("Error", 0, msg),
		})
		return
	}
	_ = h.TG.EditMessageText(context.Background(), chatID, statusID, html.EscapeString(msg))
}

func (h *ClipHandlers) sendStatus(ctx context.Context, chatType string, chatID int64, req downloader.ClipRequest, replyToMsgID int) (int, bool) {
	if chatType == telego.ChatTypePrivate && h.boolSetting(ctx, settings.WidgetProgressEnabled) {
		params := &telego.SendWidgetParams{
			ChatID:   telegoutil.ID(chatID),
			HTML:     progressWidgetHTML,
			ChatData: progressChatData(initialTaskState(req)),
		}
		if replyToMsgID > 0 {
			params.ReplyParameters = &telego.ReplyParameters{
				MessageID:                replyToMsgID,
				AllowSendingWithoutReply: true,
			}
		}
		if msg, err := h.TG.SendWidget(ctx, params); err == nil && msg != nil {
			return msg.MessageID, true
		} else if err != nil {
			h.Logger.Warn("failed to send progress widget, falling back to text", slog.Any("error", err))
		}
	}

	msg, err := h.TG.SendMessageRaw(ctx, chatID, initialStatusCard(req), replyToMsgID)
	if err != nil {
		h.Logger.Warn("failed to send status message", slog.Any("error", err))
		return -1, false
	}
	return msg.MessageID, false
}

type clipTaskState struct {
	title         string
	interval      string
	mode          string
	subsLang      string
	audioOnly     bool
	gif           bool
	stage         string
	percent       int
	statusLine    string
	translating   string
	translatedVia string

	translationFailed bool

	hashtags   []string
	url        string
	done       bool
	lastRender string
}

func initialTaskState(req downloader.ClipRequest) clipTaskState {
	return clipTaskState{
		interval:   formatInterval(req),
		mode:       formatMode(req),
		url:        req.URL,
		subsLang:   req.SubsLang,
		audioOnly:  req.AudioOnly,
		gif:        req.GIF,
		statusLine: "Initializing...",
	}
}

func (h *ClipHandlers) newCallbacks(chatID int64, statusID int, isWidget bool, parsed *downloader.ParsedCommand, req downloader.ClipRequest, replyToMsgID int) *downloader.ClipCallbacks {
	state := initialTaskState(req)
	if isWidget {
		state.lastRender = progressChatData(state)
	} else {
		state.lastRender = initialStatusCard(req)
	}
	// Callbacks fire from the job worker and, on resubmit, from the submitting goroutine; mu guards state.
	var mu sync.Mutex

	// edit re-renders the status card or widget data; callers hold mu.
	edit := func() {
		if statusID < 0 {
			return
		}
		var next string
		if isWidget {
			next = progressChatData(state)
		} else {
			next = renderStatusCard(state)
		}
		if next == state.lastRender {
			return
		}
		state.lastRender = next
		if isWidget {
			if err := h.TG.EditMessageWidgetData(context.Background(), &telego.EditMessageWidgetDataParams{
				ChatID:    telegoutil.ID(chatID),
				MessageID: statusID,
				ChatData:  next,
			}); err != nil {
				h.Logger.Warn("failed to update progress widget", slog.Any("error", err))
			}
			return
		}
		if err := h.TG.EditMessageText(context.Background(), chatID, statusID, next); err != nil {
			h.Logger.Warn("failed to update status card", slog.Any("error", err))
		}
	}

	// update applies f to the state under the lock, then re-renders the card.
	update := func(f func()) {
		mu.Lock()
		defer mu.Unlock()
		f()
		edit()
	}

	// deliver uploads the result, then drops or finalizes the status card.
	deliver := func(send func(ctx context.Context, onUpload telegram.UploadProgressCallback) error) {
		update(func() {
			state.stage = downloader.StageUpload
			state.percent = 0
			state.statusLine = "<b>Upload:</b> Uploading to Telegram..."
		})

		bgCtx := context.Background()
		onUploadProgress := func(pct int, speed, sizeStr string) {
			update(func() {
				state.stage = downloader.StageUpload
				state.percent = pct
				state.statusLine = "<b>Upload:</b> " + sizeStr
				if speed != "" {
					state.statusLine += " (" + speed + ")"
				}
			})
		}

		sendCtx, cancel := context.WithTimeout(bgCtx, uploadTimeout)
		defer cancel()
		if sendErr := send(sendCtx, onUploadProgress); sendErr != nil {
			h.Logger.Error("failed to send resulting media", slog.Any("error", sendErr))
			_ = h.TG.SendMessage(bgCtx, chatID, "Failed to send file: "+html.EscapeString(sendErr.Error()))
		}
		mu.Lock()
		defer mu.Unlock()
		if state.translationFailed {
			_, _ = h.TG.SendMessageRaw(bgCtx, chatID, "Couldn't translate the caption, so it stays in the original language. Send the link again to retry.", replyToMsgID)
		}
		if statusID > 0 {
			if (req.Shorts && req.Start == "" && req.End == "") || h.shouldDeleteStatus(bgCtx) {
				_ = h.TG.DeleteMessage(bgCtx, chatID, statusID)
			} else {
				state.done = true
				state.percent = 100
				state.statusLine = ""
				edit()
			}
		}
	}

	return &downloader.ClipCallbacks{
		OnHashtags:          func(tags []string) { update(func() { state.hashtags = tags }) },
		OnTranslation:       func(providerModel string) { update(func() { state.translatedVia = providerModel }) },
		OnTranslationFailed: func() { update(func() { state.translationFailed = true }) },

		OnTranslateAttempt: func(providerModel string) {
			update(func() {
				state.stage = downloader.StageTranslate
				target := state.translating
				if target == "" {
					target = state.subsLang
				}
				state.statusLine = fmt.Sprintf("<b>Translating:</b> %s → %s...", target, providerModel)
			})
		},

		OnStage: func(stage, detail string) {
			update(func() {
				state.stage = stage
				if stage != downloader.StageQueued && stage != downloader.StageMetadata {
					state.percent = 0
				}
				switch stage {
				case downloader.StageQueued:
					state.statusLine = "Waiting for a free slot..."
				case downloader.StageMetadata:
					if detail != "" {
						state.title = detail
					}
					state.statusLine = "Extracting metadata..."
				case downloader.StageSubtitles:
					state.statusLine = fmt.Sprintf("Extracting subtitles (%s)...", detail)
				case downloader.StageTranslate:
					state.translating = detail
					state.statusLine = fmt.Sprintf("<b>Translating:</b> %s...", detail)
				case downloader.StageDownload:
					state.statusLine = "<b>Download:</b> Downloading video..."
					if state.audioOnly {
						state.statusLine = "<b>Download:</b> Downloading audio..."
					}
				case downloader.StageReencode:
					state.statusLine = reencodeLine(state, "")
				case downloader.StageUpload:
					state.statusLine = "<b>Upload:</b> Uploading to Telegram..."
				default:
					// Unknown stages keep the previous status line (and percent).
				}
			})
		},
		OnProgress: func(p downloader.ProgressUpdate) {
			update(func() {
				state.stage = p.Stage
				state.percent = p.Percent
				switch p.Stage {
				case downloader.StageDownload:
					state.statusLine = downloadLine(p)
				case downloader.StageReencode:
					state.statusLine = reencodeLine(state, p.Speed)
				}
			})
		},
		OnDone: func(path, caption string) {
			if req.NoDesc {
				caption = ""
			}
			deliver(func(ctx context.Context, onUpload telegram.UploadProgressCallback) error {
				if req.AudioOnly {
					return h.TG.SendAudioFile(ctx, chatID, path, caption, onUpload, replyToMsgID)
				}
				return h.TG.SendVideoFile(ctx, chatID, path, caption, onUpload, replyToMsgID)
			})
		},
		OnPostDone: func(media []downloader.PostMedia, caption string) {
			if req.NoDesc {
				caption = ""
			}
			deliver(func(ctx context.Context, _ telegram.UploadProgressCallback) error {
				items := make([]telegram.AlbumItem, len(media))
				for i, m := range media {
					items[i] = telegram.AlbumItem{Path: m.Path, Video: m.Video}
				}
				return h.TG.SendAlbum(ctx, chatID, items, caption, replyToMsgID)
			})
		},
		OnError: func(errMsg string) { h.showStatusError(chatID, statusID, isWidget, errMsg) },
	}
}

func downloadLine(p downloader.ProgressUpdate) string {
	switch {
	case p.Size != "" && p.Speed != "" && p.ETA != "":
		return fmt.Sprintf("<b>Download:</b> %s (%s • ETA %s)", p.Size, p.Speed, p.ETA)
	case p.Size != "" && p.Speed != "":
		return fmt.Sprintf("<b>Download:</b> %s (%s)", p.Size, p.Speed)
	case p.Size != "":
		return "<b>Download:</b> " + p.Size
	case p.Speed != "":
		return fmt.Sprintf("<b>Download:</b> %d%% (%s)", p.Percent, p.Speed)
	}
	return fmt.Sprintf("<b>Download:</b> %d%%", p.Percent)
}

// reencodeLine describes the re-encode step; speed is empty before progress arrives.
func reencodeLine(s clipTaskState, speed string) string {
	withSpeed := func(label string) string {
		if speed == "" {
			return label + "..."
		}
		return label + " (" + speed + ")"
	}
	switch {
	case s.subsLang != "":
		if speed == "" {
			return fmt.Sprintf("<b>Re-encoding:</b> Burning subtitles (%s)...", s.subsLang)
		}
		return fmt.Sprintf("<b>Re-encoding:</b> Burning subtitles (%s • %s)", s.subsLang, speed)
	case s.audioOnly:
		if speed == "" {
			return "<b>Converting:</b> Extracting MP3 (192 kbps)..."
		}
		return fmt.Sprintf("<b>Converting:</b> Extracting MP3 (%s)", speed)
	case s.gif:
		return "<b>Re-encoding:</b> " + withSpeed("Generating GIF")
	}
	return "<b>Re-encoding:</b> " + withSpeed("Processing video")
}

func initialStatusCard(req downloader.ClipRequest) string {
	state := clipTaskState{
		interval:   formatInterval(req),
		mode:       formatMode(req),
		url:        req.URL,
		statusLine: "Processing " + html.EscapeString(req.URL) + "...",
	}
	return renderStatusCard(state)
}

func renderStatusCard(state clipTaskState) string {
	var sb strings.Builder

	verb := "Working"
	if state.done {
		verb = "Done"
	}
	if state.url != "" {
		sb.WriteString(verb + " " + html.EscapeString(state.url) + "\n")
	}

	if state.title != "" {
		sb.WriteString("\n" + html.EscapeString(state.title) + "\n")
	}

	if len(state.hashtags) > 0 {
		if state.title == "" {
			sb.WriteString("\n")
		}
		sb.WriteString("<pre>" + html.EscapeString(strings.Join(state.hashtags, " ")) + "</pre>\n")
	}

	var metaParts []string
	if state.interval != "" {
		metaParts = append(metaParts, "<code>"+html.EscapeString(state.interval)+"</code>")
	}
	if state.mode != "" {
		metaParts = append(metaParts, html.EscapeString(state.mode))
	}
	if len(metaParts) > 0 {
		if state.title == "" && len(state.hashtags) == 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(strings.Join(metaParts, " • ") + "\n")
	}
	if state.translatedVia != "" {
		sb.WriteString("Translate: <b>" + html.EscapeString(state.translatedVia) + "</b>\n")
	}

	if (state.stage == downloader.StageDownload || state.stage == downloader.StageReencode || state.stage == downloader.StageUpload || state.done) ||
		(state.percent > 0 && state.percent <= 100) {
		fmt.Fprintf(&sb, "\n<code>%s</code> %d%%\n", progressBar(state.percent, 16), state.percent)
	}

	if state.statusLine != "" && !state.done {
		sb.WriteString(state.statusLine + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func progressBar(percent, length int) string {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	if length <= 0 {
		length = 16
	}
	filled := percent * length / 100
	empty := length - filled
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", empty) + "]"
}
func formatMode(req downloader.ClipRequest) string {
	is720 := req.Quality == "720p" || req.Quality == "720"
	// withQuality builds "label (extra)" where extra lists the HQ or 720p marker.
	withQuality := func(label, extra string) string {
		switch {
		case req.HQ:
			extra = strings.TrimPrefix(extra+", HQ", ", ")
		case is720:
			extra = strings.TrimPrefix(extra+", 720p", ", ")
		}
		if extra == "" {
			return label
		}
		return label + " (" + extra + ")"
	}
	switch {
	case req.AudioOnly:
		return "MP3"
	case req.GIF:
		return withQuality("GIF", "")
	case req.SubsLang != "":
		return withQuality("Subtitles", req.SubsLang)
	case req.HQ:
		return "Clip (HQ 2K)"
	case req.Shorts:
		return ""
	}
	return withQuality("Clip", "")
}

func formatInterval(req downloader.ClipRequest) string {
	if req.Start != "" && req.End != "" {
		return fmt.Sprintf("%s – %s", req.Start, req.End)
	}
	return ""
}

func (h *ClipHandlers) shouldDeleteStatus(ctx context.Context) bool {
	return h.boolSetting(ctx, settings.ClipDeleteStatus)
}

func (h *ClipHandlers) boolSetting(ctx context.Context, key settings.Key) bool {
	return h.Services.Settings.Bool(ctx, key)
}

func (h *ClipHandlers) sendClipWidget(ctx context.Context, chatID int64, rawURL string, replyToMsgID int) bool {
	params := &telego.SendWidgetParams{
		ChatID:       telegoutil.ID(chatID),
		HTML:         clipWidgetHTML,
		ChatData:     encodeClipWidgetData(rawURL, false),
		AllowQueries: true,
	}
	if replyToMsgID > 0 {
		params.ReplyParameters = &telego.ReplyParameters{
			MessageID:                replyToMsgID,
			AllowSendingWithoutReply: true,
		}
	}
	msg, err := h.TG.SendWidget(ctx, params)
	if err != nil || msg == nil {
		if err != nil {
			h.Logger.Warn("failed to send clip widget, falling back", slog.Any("error", err))
		}
		return false
	}

	h.clipMu.Lock()
	if h.clipWidgets == nil {
		h.clipWidgets = make(map[[2]int64]pendingClipWidget)
	}
	// shortcut: evicts one arbitrary entry at the cap; use an LRU if live widgets get evicted.
	if len(h.clipWidgets) >= maxPendingWidgets {
		for k := range h.clipWidgets {
			delete(h.clipWidgets, k)
			break
		}
	}
	h.clipWidgets[[2]int64{chatID, int64(msg.MessageID)}] = pendingClipWidget{
		url:          rawURL,
		replyToMsgID: replyToMsgID,
	}
	h.clipMu.Unlock()
	return true
}

// HandleWidgetQuery processes interactive clip builder submissions from private chat widgets.
func (h *ClipHandlers) HandleWidgetQuery(ctx context.Context, q *telego.WidgetQuery) {
	if q == nil {
		return
	}
	answer := func(text string) {
		if len(text) > maxWidgetDataBytes {
			text = truncateUTF8(text, maxWidgetDataBytes)
		}
		if err := h.TG.AnswerWidgetQuery(ctx, &telego.AnswerWidgetQueryParams{
			WidgetQueryID: q.ID,
			Data:          text,
		}); err != nil {
			h.Logger.Warn("failed to answer widget query", slog.Any("error", err))
		}
	}

	if q.Chat == nil || q.Chat.Type != telego.ChatTypePrivate || q.MessageID == 0 {
		answer("unsupported")
		return
	}

	key := [2]int64{q.Chat.ID, int64(q.MessageID)}
	h.clipMu.Lock()
	pending, ok := h.clipWidgets[key]
	h.clipMu.Unlock()
	if !ok {
		answer("Session expired, resend link")
		return
	}

	spec, err := parseClipWidgetData(q.Data)
	if err != nil {
		answer(err.Error())
		return
	}

	shorts := downloader.IsDirectDownloadURL(pending.url)
	if !shorts && spec.start == "" && !spec.audioOnly {
		answer("Enter start and end times")
		return
	}

	h.clipMu.Lock()
	delete(h.clipWidgets, key)
	h.clipMu.Unlock()

	answer("ok")

	_ = h.TG.EditMessageWidgetData(ctx, &telego.EditMessageWidgetDataParams{
		ChatID:    telegoutil.ID(q.Chat.ID),
		MessageID: q.MessageID,
		ChatData:  encodeClipWidgetData(pending.url, true),
	})

	subs := spec.subsLang != "" && !spec.audioOnly
	parsed := &downloader.ParsedCommand{
		URL:       pending.url,
		Intervals: spec.intervals,
		SubsLang:  spec.subsLang,
		HQ:        spec.hq,
		GIF:       spec.gif,
		Shorts:    shorts,
		AudioOnly: spec.audioOnly,
	}
	msg := &telego.Message{
		MessageID: pending.replyToMsgID,
		Chat:      *q.Chat,
	}
	h.submitParsed(ctx, msg, parsed, spec.gif, subs, spec.audioOnly)
}

type clipWidgetSpec struct {
	gif       bool
	audioOnly bool
	hq        bool
	subsLang  string
	start     string
	end       string
	intervals []downloader.TimeInterval
}

func parseClipWidgetData(data string) (clipWidgetSpec, error) {
	if len(data) == 0 || len(data) > maxWidgetQueryBytes {
		return clipWidgetSpec{}, fmt.Errorf("invalid payload length")
	}
	parts := strings.Split(data, "|")
	if len(parts) != 5 {
		return clipWidgetSpec{}, fmt.Errorf("invalid payload format")
	}

	var spec clipWidgetSpec
	switch parts[0] {
	case "c":
	case "g":
		spec.gif = true
	case "a":
		spec.audioOnly = true
	default:
		return clipWidgetSpec{}, fmt.Errorf("invalid mode")
	}

	switch parts[1] {
	case "0":
	case "1":
		spec.hq = true
	default:
		return clipWidgetSpec{}, fmt.Errorf("invalid hq flag")
	}

	subs := strings.TrimSpace(parts[2])
	if subs != "" && subs != "none" {
		if !downloader.IsValidLangTag(subs) {
			return clipWidgetSpec{}, fmt.Errorf("invalid subtitle language")
		}
		spec.subsLang = subs
	}

	start := strings.TrimSpace(parts[3])
	end := strings.TrimSpace(parts[4])
	switch {
	case start == "" && end == "":
		spec.intervals = []downloader.TimeInterval{{Start: "", End: ""}}
	case start == "" || end == "":
		return clipWidgetSpec{}, fmt.Errorf("provide both start and end")
	default:
		startMs, err := downloader.ParseTimecode(start)
		if err != nil {
			return clipWidgetSpec{}, fmt.Errorf("invalid start time")
		}
		endMs, err := downloader.ParseTimecode(end)
		if err != nil {
			return clipWidgetSpec{}, fmt.Errorf("invalid end time")
		}
		if endMs <= startMs {
			return clipWidgetSpec{}, fmt.Errorf("end must be after start")
		}
		spec.start = start
		spec.end = end
		spec.intervals = []downloader.TimeInterval{{Start: start, End: end}}
	}

	return spec, nil
}

func progressChatData(state clipTaskState) string {
	if state.done {
		detail := state.title
		if detail == "" {
			detail = state.interval
		}
		return encodeProgressData("Done", 100, detail)
	}

	stage := "Preparing"
	switch state.stage {
	case downloader.StageQueued:
		stage = "Queued"
	case downloader.StageMetadata:
		stage = "Metadata"
	case downloader.StageSubtitles:
		stage = "Subtitles"
	case downloader.StageTranslate:
		stage = "Translating"
	case downloader.StageDownload:
		stage = "Downloading"
	case downloader.StageReencode:
		stage = "Re-encoding"
		if state.audioOnly {
			stage = "Converting"
		}
	case downloader.StageUpload:
		stage = "Uploading"
	}

	detail := plainWidgetDetail(state)
	return encodeProgressData(stage, state.percent, detail)
}

var widgetHTMLStripper = strings.NewReplacer("<b>", "", "</b>", "", "<code>", "", "</code>", "")

func plainWidgetDetail(state clipTaskState) string {
	if state.stage == downloader.StageMetadata && state.title != "" {
		return state.title
	}
	s := widgetHTMLStripper.Replace(state.statusLine)
	for _, prefix := range []string{"Download: ", "Upload: ", "Re-encoding: ", "Converting: ", "Translating: "} {
		s = strings.TrimPrefix(s, prefix)
	}
	if s == "" {
		return state.mode
	}
	return s
}

func encodeProgressData(stage string, percent int, detail string) string {
	percent = min(max(percent, 0), 100)
	payload := struct {
		S string `json:"s"`
		P int    `json:"p"`
		D string `json:"d,omitempty"`
	}{S: stage, P: percent, D: detail}
	b, _ := json.Marshal(payload)
	if len(b) <= maxWidgetDataBytes {
		return string(b)
	}
	for limit := len(detail); limit > 0 && len(b) > maxWidgetDataBytes; {
		limit = max(limit-64, 0)
		payload.D = truncateUTF8(detail, limit)
		b, _ = json.Marshal(payload)
	}
	return string(b)
}

func encodeClipWidgetData(rawURL string, queued bool) string {
	payload := struct {
		U string `json:"u"`
		Q int    `json:"q,omitempty"`
	}{U: truncateUTF8(rawURL, 120)}
	if queued {
		payload.Q = 1
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// truncateUTF8 cuts s to at most maxBytes, the ellipsis included.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return format.Truncate(s, max(maxBytes-3, 0), "...")
}
