package handlers

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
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
	req     downloader.ClipRequest
	replyTo int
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
	h.handleClipCommand(ctx, message, downloader.ModeClip)
}

func (h *ClipHandlers) Gif(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, downloader.ModeGIF)
}

func (h *ClipHandlers) Subs(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, downloader.ModeSubs)
}

func (h *ClipHandlers) MP3(ctx context.Context, message *telego.Message) {
	h.handleClipCommand(ctx, message, downloader.ModeAudio)
}

func (h *ClipHandlers) DirectLink(ctx context.Context, message *telego.Message, rawURL string) {
	if message.Chat.Type != telego.ChatTypePrivate {
		return
	}
	chatID := message.Chat.ID
	req := downloader.DirectRequest(rawURL, message.Text)
	needsClipBuilder := req.CaptionLang == "" && h.boolSetting(ctx, settings.WidgetClipEnabled)
	if needsClipBuilder && h.sendClipWidget(ctx, chatID, req, message.MessageID) {
		return
	}
	if downloader.IsDirectDownloadURL(rawURL) {
		h.submit(ctx, chatID, req, message.MessageID)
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

func (h *ClipHandlers) handleClipCommand(ctx context.Context, message *telego.Message, mode downloader.Mode) {
	if message.Chat.Type != "private" {
		return
	}
	chatID := message.Chat.ID

	args := strings.Fields(message.Text)[1:]
	if len(args) == 1 && h.boolSetting(ctx, settings.WidgetClipEnabled) {
		if u := downloader.ExtractFirstURL(args[0]); u != "" && h.sendClipWidget(ctx, chatID, widgetPreset(u, mode), message.MessageID) {
			return
		}
	}
	reqs, err := downloader.ParseRequests(args, mode)
	if err != nil {
		_ = h.TG.SendMessage(ctx, chatID, "Error: "+html.EscapeString(err.Error()))
		return
	}
	if h.tooManyClips(ctx, chatID, len(reqs)) {
		return
	}
	h.submitAll(ctx, chatID, reqs, message.MessageID)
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

// Implicit cuts the clips parsed from a command-less message.
func (h *ClipHandlers) Implicit(ctx context.Context, message *telego.Message, reqs []downloader.ClipRequest) {
	if message.Chat.Type != telego.ChatTypePrivate || h.tooManyClips(ctx, message.Chat.ID, len(reqs)) {
		return
	}
	h.submitAll(ctx, message.Chat.ID, reqs, message.MessageID)
}

func (h *ClipHandlers) submitAll(ctx context.Context, chatID int64, reqs []downloader.ClipRequest, replyTo int) {
	for _, req := range reqs {
		h.submit(ctx, chatID, req, replyTo)
	}
}

func (h *ClipHandlers) submit(ctx context.Context, chatID int64, req downloader.ClipRequest, replyTo int) {
	card := h.newCard(ctx, chatID, req, replyTo)
	if err := h.downloads.Submit(context.WithoutCancel(ctx), req, card); err != nil {
		card.Fail("Error: " + err.Error())
	}
}

type clipCard struct {
	h        *ClipHandlers
	chatID   int64
	replyTo  int
	statusID int
	isWidget bool

	mu         sync.Mutex
	view       cardView
	lastRender string
}

type cardView struct {
	req   downloader.ClipRequest
	state downloader.JobState
	done  bool
}

func (h *ClipHandlers) newCard(ctx context.Context, chatID int64, req downloader.ClipRequest, replyTo int) *clipCard {
	c := &clipCard{h: h, chatID: chatID, replyTo: replyTo, statusID: -1, view: cardView{req: req}}
	if h.boolSetting(ctx, settings.WidgetProgressEnabled) {
		c.lastRender = progressChatData(c.view)
		params := &telego.SendWidgetParams{
			ChatID:   telegoutil.ID(chatID),
			HTML:     progressWidgetHTML,
			ChatData: c.lastRender,
		}
		if replyTo > 0 {
			params.ReplyParameters = &telego.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
		}
		msg, err := h.TG.SendWidget(ctx, params)
		if err == nil && msg != nil {
			c.statusID, c.isWidget = msg.MessageID, true
			return c
		}
		if err != nil {
			h.Logger.Warn("failed to send progress widget, falling back to text", slog.Any("error", err))
		}
	}

	c.lastRender = renderStatusCard(c.view)
	msg, err := h.TG.SendMessageRaw(ctx, chatID, c.lastRender, replyTo)
	if err != nil {
		h.Logger.Warn("failed to send status message", slog.Any("error", err))
		return c
	}
	c.statusID = msg.MessageID
	return c
}

func (c *clipCard) Update(state downloader.JobState) {
	c.change(func(v *cardView) { v.state = state })
}

func (c *clipCard) change(f func(v *cardView)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(&c.view)
	if c.statusID < 0 {
		return
	}
	render := renderStatusCard
	if c.isWidget {
		render = progressChatData
	}
	next := render(c.view)
	if next == c.lastRender {
		return
	}
	if err := c.edit(next); err != nil {
		c.h.Logger.Warn("failed to update status message", slog.Any("error", err))
		return
	}
	c.lastRender = next
}

const statusTimeout = 30 * time.Second

func (c *clipCard) edit(content string) error {
	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()
	if c.isWidget {
		return c.h.TG.EditMessageWidgetData(ctx, &telego.EditMessageWidgetDataParams{
			ChatID:    telegoutil.ID(c.chatID),
			MessageID: c.statusID,
			ChatData:  content,
		})
	}
	return c.h.TG.EditMessageText(ctx, c.chatID, c.statusID, content)
}

// Fail shows message on the card, or sends it as a reply when there is no card to edit.
func (c *clipCard) Fail(message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.statusID > 0 {
		content := html.EscapeString(message)
		if c.isWidget {
			content = encodeProgressData("Error", 0, message)
		}
		err := c.edit(content)
		if err == nil {
			return
		}
		c.h.Logger.Warn("failed to show the error on the status message", slog.Any("error", err))
	}
	c.reply(message)
}

func (c *clipCard) reply(text string) {
	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()
	if _, err := c.h.TG.SendMessageRaw(ctx, c.chatID, html.EscapeString(text), c.replyTo); err != nil {
		c.h.Logger.Warn("failed to send reply", slog.Any("error", err))
	}
}

func (c *clipCard) Done(res downloader.Result) {
	ctx := context.Background()
	if err := c.send(ctx, res); err != nil {
		c.h.Logger.Error("failed to send resulting media", slog.Any("error", err))
		c.Fail("Failed to send file: " + err.Error())
		return
	}
	if res.TranslationFailed {
		c.reply("Couldn't translate the caption, so it stays in the original language. Send the link again to retry.")
	}
	req := c.view.req
	if c.statusID > 0 && (req.Shorts && req.Full() || c.h.boolSetting(ctx, settings.ClipDeleteStatus)) {
		_ = c.h.TG.DeleteMessage(ctx, c.chatID, c.statusID)
		return
	}
	c.change(func(v *cardView) { v.done = true })
}

func (c *clipCard) send(ctx context.Context, res downloader.Result) error {
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	req, caption := c.view.req, res.Caption
	if req.NoDesc {
		caption = ""
	}
	if res.Post {
		items := make([]telegram.AlbumItem, len(res.Media))
		for i, m := range res.Media {
			items[i] = telegram.AlbumItem{Path: m.Path, Video: m.Video}
		}
		return c.h.TG.SendAlbum(ctx, c.chatID, items, caption, c.replyTo)
	}
	onUpload := func(pct int, speed, size string) {
		c.change(func(v *cardView) {
			v.state.Stage = downloader.StageUpload
			v.state.Progress = downloader.ProgressUpdate{Percent: pct, Speed: speed, Size: size}
		})
	}
	if req.AudioOnly {
		return c.h.TG.SendAudioFile(ctx, c.chatID, res.Media[0].Path, caption, onUpload, c.replyTo)
	}
	return c.h.TG.SendVideoFile(ctx, c.chatID, res.Media[0].Path, caption, onUpload, c.replyTo)
}

type stageText struct {
	heading string
	label   string
	text    string
}

func describeStage(v cardView) stageText {
	detail, started := v.state.Detail, v.state.Progress != (downloader.ProgressUpdate{})
	switch v.state.Stage {
	case downloader.StageQueued:
		return stageText{"", "Queued", "Waiting for a free slot..."}
	case downloader.StageMetadata:
		return stageText{"", "Metadata", "Extracting metadata..."}
	case downloader.StageSubtitles:
		return stageText{"", "Subtitles", "Extracting subtitles (" + detail + ")..."}
	case downloader.StageTranslate:
		return stageText{"Translating", "Translating", detail + "..."}
	case downloader.StageDownload:
		text := "Downloading video..."
		if started {
			text = transferText(v.state.Progress)
		} else if v.req.AudioOnly {
			text = "Downloading audio..."
		}
		return stageText{"Download", "Downloading", text}
	case downloader.StageReencode:
		if v.req.AudioOnly {
			return stageText{"Converting", "Converting", reencodeText(v.req, v.state.Progress.Speed)}
		}
		return stageText{"Re-encoding", "Re-encoding", reencodeText(v.req, v.state.Progress.Speed)}
	case downloader.StageUpload:
		text := "Uploading to Telegram..."
		if started {
			text = transferText(v.state.Progress)
		}
		return stageText{"Upload", "Uploading", text}
	}
	return stageText{"", "Preparing", "Processing " + v.req.URL + "..."}
}

func statusLine(v cardView) string {
	st := describeStage(v)
	if st.heading == "" {
		return html.EscapeString(st.text)
	}
	return "<b>" + st.heading + ":</b> " + html.EscapeString(st.text)
}

func transferText(p downloader.ProgressUpdate) string {
	text := p.Size
	if text == "" {
		text = fmt.Sprintf("%d%%", p.Percent)
	}
	switch {
	case p.Speed == "":
		return text
	case p.Size != "" && p.ETA != "":
		return fmt.Sprintf("%s (%s • ETA %s)", text, p.Speed, p.ETA)
	}
	return fmt.Sprintf("%s (%s)", text, p.Speed)
}

func reencodeText(req downloader.ClipRequest, speed string) string {
	text := "Processing video"
	switch {
	case req.SubsLang != "" && speed != "":
		return fmt.Sprintf("Burning subtitles (%s • %s)", req.SubsLang, speed)
	case req.SubsLang != "":
		return fmt.Sprintf("Burning subtitles (%s)...", req.SubsLang)
	case req.AudioOnly && speed == "":
		return "Extracting MP3 (192 kbps)..."
	case req.AudioOnly:
		text = "Extracting MP3"
	case req.GIF:
		text = "Generating GIF"
	}
	if speed == "" {
		return text + "..."
	}
	return text + " (" + speed + ")"
}

func renderStatusCard(v cardView) string {
	var sb strings.Builder

	verb := "Working"
	if v.done {
		verb = "Done"
	}
	if v.req.URL != "" {
		sb.WriteString(verb + " " + html.EscapeString(v.req.URL) + "\n")
	}

	if v.state.Title != "" {
		sb.WriteString("\n" + html.EscapeString(v.state.Title) + "\n")
	}

	if len(v.state.Hashtags) > 0 {
		if v.state.Title == "" {
			sb.WriteString("\n")
		}
		sb.WriteString("<pre>" + html.EscapeString(strings.Join(v.state.Hashtags, " ")) + "</pre>\n")
	}

	var metaParts []string
	if interval := formatInterval(v.req); interval != "" {
		metaParts = append(metaParts, "<code>"+html.EscapeString(interval)+"</code>")
	}
	if mode := formatMode(v.req); mode != "" {
		metaParts = append(metaParts, html.EscapeString(mode))
	}
	if len(metaParts) > 0 {
		if v.state.Title == "" && len(v.state.Hashtags) == 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(strings.Join(metaParts, " • ") + "\n")
	}
	if v.state.Translator != "" {
		sb.WriteString("Translate: <b>" + html.EscapeString(v.state.Translator) + "</b>\n")
	}

	percent := v.state.Progress.Percent
	if v.done {
		percent = 100
	}
	switch stage := v.state.Stage; {
	case v.done, percent > 0, stage == downloader.StageDownload, stage == downloader.StageReencode, stage == downloader.StageUpload:
		fmt.Fprintf(&sb, "\n<code>%s</code> %d%%\n", progressBar(percent, 16), percent)
	}

	if !v.done {
		sb.WriteString(statusLine(v) + "\n")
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

func (h *ClipHandlers) boolSetting(ctx context.Context, key settings.Key) bool {
	return h.Services.Settings.Bool(ctx, key)
}

func widgetPreset(rawURL string, mode downloader.Mode) downloader.ClipRequest {
	req := downloader.ClipRequest{URL: rawURL, GIF: mode == downloader.ModeGIF, AudioOnly: mode == downloader.ModeAudio}
	if mode == downloader.ModeSubs {
		req.SubsLang = "en"
	}
	return req
}

func presetScript(req downloader.ClipRequest) string {
	var js string
	switch {
	case req.GIF:
		js += "document.querySelector('[data-m=g]').click();"
	case req.AudioOnly:
		js += "document.querySelector('[data-m=a]').click();"
	}
	if req.HQ {
		js += "document.getElementById('hq').checked=true;"
	}
	if downloader.IsValidLangTag(req.SubsLang) {
		js += "document.getElementById('sb').value='" + req.SubsLang + "';"
	}
	if js == "" {
		return ""
	}
	return "<script>" + js + "</script>\n"
}

func (h *ClipHandlers) sendClipWidget(ctx context.Context, chatID int64, req downloader.ClipRequest, replyToMsgID int) bool {
	params := &telego.SendWidgetParams{
		ChatID:       telegoutil.ID(chatID),
		HTML:         strings.Replace(clipWidgetHTML, "</body>", presetScript(req)+"</body>", 1),
		ChatData:     encodeClipWidgetData(req.URL, false),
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
	h.clipWidgets[[2]int64{chatID, int64(msg.MessageID)}] = pendingClipWidget{req: req, replyTo: replyToMsgID}
	h.clipMu.Unlock()
	return true
}

var errWidgetExpired = errors.New("session expired, resend the link")

func (h *ClipHandlers) claimWidget(chatID int64, messageID int, data string) (downloader.ClipRequest, int, error) {
	key := [2]int64{chatID, int64(messageID)}
	h.clipMu.Lock()
	defer h.clipMu.Unlock()
	pending, ok := h.clipWidgets[key]
	if !ok {
		return downloader.ClipRequest{}, 0, errWidgetExpired
	}
	req, err := parseClipWidgetData(data)
	if err != nil {
		return downloader.ClipRequest{}, 0, err
	}
	req.URL = pending.req.URL
	req.Shorts = downloader.IsDirectDownloadURL(req.URL)
	req.NoDesc = pending.req.NoDesc
	if req.Full() && !req.AudioOnly && (!req.Shorts || req.GIF || req.SubsLang != "") {
		return downloader.ClipRequest{}, 0, errNeedTimes
	}
	delete(h.clipWidgets, key)
	return req, pending.replyTo, nil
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

	req, replyTo, err := h.claimWidget(q.Chat.ID, q.MessageID, q.Data)
	if err != nil {
		answer(err.Error())
		return
	}
	answer("ok")

	_ = h.TG.EditMessageWidgetData(ctx, &telego.EditMessageWidgetDataParams{
		ChatID:    telegoutil.ID(q.Chat.ID),
		MessageID: q.MessageID,
		ChatData:  encodeClipWidgetData(req.URL, true),
	})

	h.submit(ctx, q.Chat.ID, req, replyTo)
}

var errNeedTimes = errors.New("enter start and end times")

func parseClipWidgetData(data string) (downloader.ClipRequest, error) {
	if len(data) == 0 || len(data) > maxWidgetQueryBytes {
		return downloader.ClipRequest{}, errors.New("invalid payload length")
	}
	parts := strings.Split(data, "|")
	if len(parts) != 5 {
		return downloader.ClipRequest{}, errors.New("invalid payload format")
	}

	var req downloader.ClipRequest
	switch parts[0] {
	case "c":
	case "g":
		req.GIF = true
	case "a":
		req.AudioOnly = true
	default:
		return downloader.ClipRequest{}, errors.New("invalid mode")
	}

	switch parts[1] {
	case "0":
	case "1":
		req.HQ = true
	default:
		return downloader.ClipRequest{}, errors.New("invalid hq flag")
	}

	if subs := strings.TrimSpace(parts[2]); subs != "" && subs != "none" {
		if !downloader.IsValidLangTag(subs) {
			return downloader.ClipRequest{}, errors.New("invalid subtitle language")
		}
		if !req.AudioOnly {
			req.SubsLang = subs
		}
	}

	req.Start, req.End = strings.TrimSpace(parts[3]), strings.TrimSpace(parts[4])
	if !req.Full() && (req.Start == "" || req.End == "") {
		return downloader.ClipRequest{}, errNeedTimes
	}
	// Go's number parser also accepts "NaN", "Inf", "1e9" and "0x1f".
	if strings.ContainsFunc(req.Start+req.End, func(r rune) bool { return !strings.ContainsRune("0123456789:.", r) }) {
		return downloader.ClipRequest{}, errors.New("use digits in the times, like 1:05.5")
	}
	if _, _, err := req.Bounds(); err != nil {
		return downloader.ClipRequest{}, err
	}
	return req, nil
}

func progressChatData(v cardView) string {
	if v.done {
		detail := v.state.Title
		if detail == "" {
			detail = formatInterval(v.req)
		}
		return encodeProgressData("Done", 100, detail)
	}

	st := describeStage(v)
	switch {
	case v.state.Stage == "":
		st.text = "Initializing..."
	case v.state.Stage == downloader.StageMetadata && v.state.Title != "":
		st.text = v.state.Title
	}
	return encodeProgressData(st.label, v.state.Progress.Percent, st.text)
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
