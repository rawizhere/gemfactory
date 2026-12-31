package telegram

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"log/slog"

	"github.com/mymmrac/telego"
	"github.com/mymmrac/telego/telegoapi"
	th "github.com/mymmrac/telego/telegohandler"
	"github.com/mymmrac/telego/telegoutil"

	"gemfactory/internal/format"
	"gemfactory/internal/media"
)

const (
	maxMessageLength = 4000
	chunkSendDelay   = 350 * time.Millisecond
)

type Client struct {
	bot    *telego.Bot
	logger *slog.Logger
}

type slogLogger struct {
	l        *slog.Logger
	redactor *strings.Replacer
}

func (z slogLogger) redact(msg string) string {
	if z.redactor == nil {
		return msg
	}
	return z.redactor.Replace(msg)
}

func (z slogLogger) Debugf(format string, args ...any) {
	z.l.Debug(z.redact(fmt.Sprintf(format, args...)))
}

func (z slogLogger) Errorf(format string, args ...any) {
	z.l.Error(z.redact(fmt.Sprintf(format, args...)))
}

type retryCaller struct {
	next telegoapi.Caller
	log  *slog.Logger
}

func (c retryCaller) Call(ctx context.Context, url string, data *telegoapi.RequestData) (*telegoapi.Response, error) {
	res, err := c.next.Call(ctx, url, data)
	if ctx.Err() != nil || data.BodyStream != nil {
		return res, err
	}
	if err == nil && res != nil && res.Error != nil && res.ErrorCode == http.StatusTooManyRequests {
		delay := parseRetryAfter(res)
		if delay <= 0 || delay > 10*time.Second {
			return res, err
		}
		c.log.Warn("telegram rate limited, waiting before retry", slog.Duration("delay", delay))
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(delay):
		}
		return c.next.Call(ctx, url, data)
	}
	if err == nil {
		return res, nil
	}
	c.log.Warn("telegram api call failed, retrying once", slog.Any("error", err))
	return c.next.Call(ctx, url, data)
}

func parseRetryAfter(res *telegoapi.Response) time.Duration {
	if res == nil || res.Error == nil || res.Parameters == nil || res.Parameters.RetryAfter <= 0 {
		return 0
	}
	return time.Duration(res.Parameters.RetryAfter) * time.Second
}

// NewClient creates the bot client; opts override the defaults, e.g. the API server in tests.
func NewClient(botToken string, logger *slog.Logger, opts ...telego.BotOption) (*Client, error) {
	var redactor *strings.Replacer
	if botToken != "" {
		redactor = strings.NewReplacer(botToken, "[REDACTED_TOKEN]")
	}
	bot, err := telego.NewBot(botToken, append([]telego.BotOption{
		telego.WithAPICaller(retryCaller{next: telegoapi.DefaultFastHTTPCaller, log: logger}),
		telego.WithLogger(slogLogger{l: logger, redactor: redactor}),
	}, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("failed to create bot API: %w", err)
	}

	return &Client{
		bot:    bot,
		logger: logger,
	}, nil
}

func (c *Client) Start(ctx context.Context, menus []telego.SetMyCommandsParams, registerRoutes func(*th.BotHandler)) error {

	me, err := c.bot.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("failed to get bot info: %w", err)
	}
	c.logger.Info("Bot started", slog.String("username", me.Username))

	_ = c.bot.DeleteWebhook(ctx, &telego.DeleteWebhookParams{DropPendingUpdates: true})

	for i := range menus {
		menu := &menus[i]
		if err := c.bot.SetMyCommands(ctx, menu); err != nil {
			c.logger.Error("Failed to set bot commands", slog.Any("scope", menu.Scope), slog.Any("error", err))
		}
	}

	c.logger.Info("Starting to fetch updates")
	updatesChan, err := c.bot.UpdatesViaLongPolling(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to create updates channel: %w", err)
	}

	bh, err := th.NewBotHandler(c.bot, updatesChan)
	if err != nil {
		return fmt.Errorf("failed to create bot handler: %w", err)
	}
	registerRoutes(bh)

	// Blocks until the updates channel closes (ctx cancellation) or Stop is called.
	return bh.Start()
}

func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) error {
	return c.SendMessageWithMarkup(ctx, chatID, text, nil)
}

func (c *Client) SendMessageWithMarkup(ctx context.Context, chatID int64, text string, markup telego.ReplyMarkup) error {
	chunks := splitMessage(text, maxMessageLength)
	for i, chunk := range chunks {
		if i > 0 {
			// Brief pause between chunks so Telegram delivers them in order.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(chunkSendDelay):
			}
		}

		params := telegoutil.Message(telegoutil.ID(chatID), chunk).WithParseMode(telego.ModeHTML)
		params.LinkPreviewOptions = &telego.LinkPreviewOptions{IsDisabled: true}

		if i == len(chunks)-1 && markup != nil {
			params.ReplyMarkup = markup
		}

		_, err := c.bot.SendMessage(ctx, params)
		if err != nil {
			c.logger.Error("Failed to send message", slog.Int64("chat_id", chatID), slog.Any("error", err))
			return err
		}
	}
	return nil
}

func (c *Client) EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int, markup *telego.InlineKeyboardMarkup) error {
	params := &telego.EditMessageReplyMarkupParams{
		ChatID:      telegoutil.ID(chatID),
		MessageID:   messageID,
		ReplyMarkup: markup,
	}

	_, err := c.bot.EditMessageReplyMarkup(ctx, params)
	if err != nil {
		c.logger.Error("Failed to edit message reply markup", slog.Int64("chat_id", chatID), slog.Int("message_id", messageID), slog.Any("error", err))
	}
	return err
}

func (c *Client) SendMessageRaw(ctx context.Context, chatID int64, text string, replyToMsgID ...int) (*telego.Message, error) {
	params := telegoutil.Message(telegoutil.ID(chatID), text).WithParseMode(telego.ModeHTML)
	params.LinkPreviewOptions = &telego.LinkPreviewOptions{IsDisabled: true}
	if len(replyToMsgID) > 0 && replyToMsgID[0] > 0 {
		params.ReplyParameters = replyTo(replyToMsgID[0])
	}
	return c.bot.SendMessage(ctx, params)
}

type callbackAnswerKey struct{}

// TrackCallbackAnswer returns a context in which a successful AnswerCallbackQuery sets answered.
func TrackCallbackAnswer(ctx context.Context) (tracked context.Context, answered *atomic.Bool) {
	answered = &atomic.Bool{}
	return context.WithValue(ctx, callbackAnswerKey{}, answered), answered
}

// AnswerCallbackQuery stops the button from spinning and shows text as a toast, or as an alert if showAlert is set.
func (c *Client) AnswerCallbackQuery(ctx context.Context, queryID, text string, showAlert bool) error {
	params := &telego.AnswerCallbackQueryParams{CallbackQueryID: queryID, Text: text, ShowAlert: showAlert}
	if err := c.bot.AnswerCallbackQuery(ctx, params); err != nil {
		return err
	}
	if answered, ok := ctx.Value(callbackAnswerKey{}).(*atomic.Bool); ok {
		answered.Store(true)
	}
	return nil
}

// SendTyping shows the "typing…" status; failures are only logged.
func (c *Client) SendTyping(ctx context.Context, chatID int64, threadID int) {
	err := c.bot.SendChatAction(ctx, &telego.SendChatActionParams{
		ChatID:          telegoutil.ID(chatID),
		MessageThreadID: threadID,
		Action:          telego.ChatActionTyping,
	})
	if err != nil {
		c.logger.Debug("Failed to send typing action", slog.Int64("chat_id", chatID), slog.Any("error", err))
	}
}

func (c *Client) EditMessageText(ctx context.Context, chatID int64, messageID int, text string) error {
	params := &telego.EditMessageTextParams{
		ChatID:    telegoutil.ID(chatID),
		MessageID: messageID,
		Text:      text,
		ParseMode: telego.ModeHTML,
	}
	params.LinkPreviewOptions = &telego.LinkPreviewOptions{IsDisabled: true}
	_, err := c.bot.EditMessageText(ctx, params)
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	if err != nil {
		c.logger.Warn("Failed to edit message", slog.Int64("chat_id", chatID), slog.Int("message_id", messageID), slog.Any("error", err))
	}
	return err
}

// probeDims returns width, height and rounded duration (seconds) of a video, or zeros when probing fails.
func probeDims(ctx context.Context, path string) (w, h, dur int) {
	info, err := media.ProbeContext(ctx, path)
	if err != nil {
		return 0, 0, 0
	}
	return info.Width, info.Height, int(info.FormatDuration + 0.5)
}

func generateVideoThumbnail(ctx context.Context, filePath string) string {
	tmp, err := os.CreateTemp(filepath.Dir(filePath), "thumb-*.jpg")
	if err != nil {
		return ""
	}
	thumbPath := tmp.Name()
	_ = tmp.Close()

	bin := os.Getenv("FFMPEG_BINARY")
	if bin == "" {
		bin = "ffmpeg"
	}
	// Try 0.5s in first, then the very first frame for clips shorter than that.
	for _, offset := range []string{"00:00:00.500", "00:00:00.000"} {
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cmd := exec.CommandContext(tctx, bin, "-y", "-nostdin", "-hide_banner", "-ss", offset, "-i", filePath,
			"-vframes", "1", "-q:v", "2", "-vf", "scale=320:-2", thumbPath)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		err := cmd.Run()
		cancel()
		if err != nil {
			continue
		}
		if info, err := os.Stat(thumbPath); err == nil && info.Size() > 0 {
			return thumbPath
		}
		_ = os.Remove(thumbPath)
		return ""
	}
	_ = os.Remove(thumbPath)
	return ""
}

// replyTo builds ReplyParameters for a message id, or nil when there is nothing to reply to.
func replyTo(id int) *telego.ReplyParameters {
	if id <= 0 {
		return nil
	}
	return &telego.ReplyParameters{MessageID: id, AllowSendingWithoutReply: true}
}

// sendErr logs a failed send and wraps it.
func (c *Client) sendErr(kind string, chatID int64, file string, err error) error {
	c.logger.Error("Failed to send "+kind, slog.Int64("chat_id", chatID), slog.String("file", file), slog.Any("error", err))
	return fmt.Errorf("send %s: %w", kind, err)
}

type UploadProgressCallback func(pct int, speed, sizeStr string)

type progressFileReader struct {
	file       *os.File
	total      int64
	read       int64
	lastRead   int64
	lastEmitAt time.Time
	onProgress UploadProgressCallback
}

func newProgressFileReader(f *os.File, total int64, onProgress UploadProgressCallback) *progressFileReader {
	return &progressFileReader{
		file:       f,
		total:      total,
		lastEmitAt: time.Now(),
		onProgress: onProgress,
	}
}

func (p *progressFileReader) Read(b []byte) (int, error) {
	n, err := p.file.Read(b)
	if n > 0 {
		p.read += int64(n)
		if p.onProgress != nil && p.total > 0 {
			now := time.Now()
			elapsed := now.Sub(p.lastEmitAt)
			if elapsed >= 1500*time.Millisecond || p.read >= p.total {
				pct := int(float64(p.read) / float64(p.total) * 100)
				if pct > 100 {
					pct = 100
				}
				bytesDiff := p.read - p.lastRead
				var speedStr string
				if elapsed.Seconds() > 0 && bytesDiff > 0 {
					speedBps := float64(bytesDiff) / elapsed.Seconds()
					speedStr = formatSpeed(speedBps)
				}
				sizeStr := format.Bytes(p.read) + " / " + format.Bytes(p.total)
				p.lastEmitAt = now
				p.lastRead = p.read
				p.onProgress(pct, speedStr, sizeStr)
			}
		}
	}
	return n, err
}

func (p *progressFileReader) Name() string {
	return p.file.Name()
}

func formatSpeed(bytesPerSec float64) string {
	return format.Bytes(int64(bytesPerSec)) + "/s"
}

// openUpload opens filePath for upload, wrapping it to report progress when onProgress is set.
func openUpload(filePath string, onProgress UploadProgressCallback) (*os.File, telegoapi.NamedReader, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, nil, err
	}
	if stat, statErr := f.Stat(); statErr == nil && stat.Size() > 0 && onProgress != nil {
		return f, newProgressFileReader(f, stat.Size(), onProgress), nil
	}
	return f, f, nil
}

func asyncProgress(cb UploadProgressCallback) (UploadProgressCallback, func()) {
	if cb == nil {
		return nil, func() {}
	}
	type update struct {
		pct            int
		speed, sizeStr string
	}
	ch := make(chan update, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for u := range ch {
			cb(u.pct, u.speed, u.sizeStr)
		}
	}()
	wrapped := func(pct int, speed, sizeStr string) {
		u := update{pct: pct, speed: speed, sizeStr: sizeStr}
		select {
		case ch <- u:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- u:
			default:
			}
		}
	}
	return wrapped, func() {
		close(ch)
		<-done
	}
}

func (c *Client) SendVideoFile(ctx context.Context, chatID int64, filePath, caption string, onProgress UploadProgressCallback, replyToMsgID int) error {
	cb, stopProgress := asyncProgress(onProgress)
	defer stopProgress()
	f, fileReader, err := openUpload(filePath, cb)
	if err != nil {
		return fmt.Errorf("open video file: %w", err)
	}
	defer func() { _ = f.Close() }()

	video := telegoutil.Video(telegoutil.ID(chatID), telegoutil.File(fileReader))
	if caption != "" {
		video = video.WithCaption(caption).WithParseMode(telego.ModeHTML)
	}
	video = video.WithSupportsStreaming()
	video.ReplyParameters = replyTo(replyToMsgID)
	if w, h, dur := probeDims(ctx, filePath); w > 0 && h > 0 {
		video = video.WithWidth(w).WithHeight(h)
		if dur > 0 {
			video = video.WithDuration(dur)
		}
	}

	if thumbPath := generateVideoThumbnail(ctx, filePath); thumbPath != "" {
		defer func() { _ = os.Remove(thumbPath) }()
		if thumbFile, err := os.Open(thumbPath); err == nil {
			defer func() { _ = thumbFile.Close() }()
			thumb := telegoutil.File(thumbFile)
			video = video.WithThumbnail(&thumb)
		}
	}

	if _, err := c.bot.SendVideo(ctx, video); err != nil {
		return c.sendErr("video", chatID, filePath, err)
	}
	return nil
}

// AlbumItem is one photo or video of a media group.
type AlbumItem struct {
	Path  string
	Video bool
}

// albumMaxItems and albumMaxBytes split large posts into several media groups (Bot API: 2-10 items, ~50 MB per request).
const (
	albumMaxItems = 10
	albumMaxBytes = 49 << 20
)

// SendAlbum sends photos/videos as media groups with the caption on the first item; a lone item goes as a plain photo or video.
func (c *Client) SendAlbum(ctx context.Context, chatID int64, items []AlbumItem, caption string, replyToMsgID int) error {
	for i, chunk := range chunkAlbum(items) {
		if i > 0 {
			caption, replyToMsgID = "", 0
		}
		if err := c.sendAlbumChunk(ctx, chatID, chunk, caption, replyToMsgID); err != nil {
			return err
		}
	}
	return nil
}

func chunkAlbum(items []AlbumItem) [][]AlbumItem {
	var chunks [][]AlbumItem
	var cur []AlbumItem
	var curBytes int64
	for _, it := range items {
		var size int64
		if st, err := os.Stat(it.Path); err == nil {
			size = st.Size()
		}
		if len(cur) == albumMaxItems || (len(cur) > 0 && curBytes+size > albumMaxBytes) {
			chunks = append(chunks, cur)
			cur, curBytes = nil, 0
		}
		cur = append(cur, it)
		curBytes += size
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

func (c *Client) sendAlbumChunk(ctx context.Context, chatID int64, chunk []AlbumItem, caption string, replyToMsgID int) error {
	if len(chunk) == 1 {
		if chunk[0].Video {
			return c.SendVideoFile(ctx, chatID, chunk[0].Path, caption, nil, replyToMsgID)
		}
		return c.sendPhotoFile(ctx, chatID, chunk[0].Path, caption, replyToMsgID)
	}

	media := make([]telego.InputMedia, 0, len(chunk))
	for i, it := range chunk {
		f, err := os.Open(it.Path)
		if err != nil {
			return fmt.Errorf("open album file: %w", err)
		}
		defer func() { _ = f.Close() }()
		itemCaption := ""
		if i == 0 {
			itemCaption = caption
		}
		if it.Video {
			v := telegoutil.MediaVideo(telegoutil.File(f)).WithSupportsStreaming()
			if w, h, dur := probeDims(ctx, it.Path); w > 0 && h > 0 {
				v = v.WithWidth(w).WithHeight(h).WithDuration(dur)
			}
			if itemCaption != "" {
				v = v.WithCaption(itemCaption).WithParseMode(telego.ModeHTML)
			}
			media = append(media, v)
			continue
		}
		p := telegoutil.MediaPhoto(telegoutil.File(f))
		if itemCaption != "" {
			p = p.WithCaption(itemCaption).WithParseMode(telego.ModeHTML)
		}
		media = append(media, p)
	}

	group := telegoutil.MediaGroup(telegoutil.ID(chatID), media...)
	group.ReplyParameters = replyTo(replyToMsgID)
	if _, err := c.bot.SendMediaGroup(ctx, group); err != nil {
		return c.sendErr("media group", chatID, fmt.Sprintf("%d items", len(chunk)), err)
	}
	return nil
}

func (c *Client) sendPhotoFile(ctx context.Context, chatID int64, filePath, caption string, replyToMsgID int) error {
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open photo file: %w", err)
	}
	defer func() { _ = f.Close() }()

	photo := telegoutil.Photo(telegoutil.ID(chatID), telegoutil.File(f))
	if caption != "" {
		photo = photo.WithCaption(caption).WithParseMode(telego.ModeHTML)
	}
	photo.ReplyParameters = replyTo(replyToMsgID)
	if _, err := c.bot.SendPhoto(ctx, photo); err != nil {
		return c.sendErr("photo", chatID, filePath, err)
	}
	return nil
}

func (c *Client) SendAudioFile(ctx context.Context, chatID int64, filePath, caption string, onProgress UploadProgressCallback, replyToMsgID int) error {
	cb, stopProgress := asyncProgress(onProgress)
	defer stopProgress()
	f, fileReader, err := openUpload(filePath, cb)
	if err != nil {
		return fmt.Errorf("open audio file: %w", err)
	}
	defer func() { _ = f.Close() }()

	audio := telegoutil.Audio(telegoutil.ID(chatID), telegoutil.File(fileReader))
	if caption != "" {
		audio = audio.WithCaption(caption).WithParseMode(telego.ModeHTML)
	}
	audio.ReplyParameters = replyTo(replyToMsgID)

	if _, err := c.bot.SendAudio(ctx, audio); err != nil {
		return c.sendErr("audio", chatID, filePath, err)
	}
	return nil
}

func (c *Client) DeleteMessage(ctx context.Context, chatID int64, messageID int) error {
	return c.bot.DeleteMessage(ctx, &telego.DeleteMessageParams{
		ChatID:    telegoutil.ID(chatID),
		MessageID: messageID,
	})
}

func (c *Client) SendWidget(ctx context.Context, params *telego.SendWidgetParams) (*telego.Message, error) {
	return c.bot.SendWidget(ctx, params)
}

func (c *Client) EditMessageWidgetData(ctx context.Context, params *telego.EditMessageWidgetDataParams) error {
	return c.bot.EditMessageWidgetData(ctx, params)
}

func (c *Client) AnswerWidgetQuery(ctx context.Context, params *telego.AnswerWidgetQueryParams) error {
	return c.bot.AnswerWidgetQuery(ctx, params)
}

var htmlTagRe = regexp.MustCompile(`</?([a-zA-Z][a-zA-Z0-9]*)[^>]*/?>`)

func splitMessage(text string, limit int) []string {
	if len(text) <= limit {
		return []string{text}
	}

	var chunks []string
	var current strings.Builder

	flush := func() {
		if current.Len() > 0 {
			chunks = append(chunks, current.String())
			current.Reset()
		}
	}

	for _, line := range strings.Split(text, "\n") {
		if len(line) > limit {
			flush()
			for len(line) > limit {
				cut := splitPoint(line, limit)
				chunks = append(chunks, line[:cut])
				line = strings.TrimLeft(line[cut:], " ")
			}
			if line != "" {
				current.WriteString(line)
			}
			continue
		}
		if current.Len()+len(line)+1 > limit && current.Len() > 0 {
			flush()
		}

		if current.Len() > 0 {
			current.WriteString("\n")
		}
		current.WriteString(line)
	}
	flush()

	return rebalanceHTMLTags(chunks)
}

// splitPoint picks where to cut a line longer than limit: at a space or comma if possible, never inside a tag or entity.
func splitPoint(line string, limit int) int {
	if i := strings.LastIndexAny(line[:limit], " ,"); i > 0 {
		if cut := beforeOpen(line, i); cut > 0 {
			return cut
		}
	}
	end := limit
	for end > 0 && !utf8.RuneStart(line[end]) {
		end--
	}
	if cut := beforeOpen(line, end); cut > 0 {
		return cut
	}
	return limit
}

// beforeOpen moves cut back to the start of the tag or entity it would split.
func beforeOpen(s string, cut int) int {
	if i := strings.LastIndexByte(s[:cut], '<'); i >= 0 && !strings.Contains(s[i:cut], ">") {
		cut = i
	}
	if i := strings.LastIndexByte(s[:cut], '&'); i >= 0 && !strings.Contains(s[i:cut], ";") {
		cut = i
	}
	return cut
}

// rebalanceHTMLTags closes tags still open at the end of each chunk and reopens
// them with their original opening tag (preserving attributes) at the start of the next chunk.
func rebalanceHTMLTags(chunks []string) []string {
	type openTag struct {
		name string
		raw  string
	}
	out := make([]string, len(chunks))
	var open []openTag

	for i, chunk := range chunks {
		var prefix strings.Builder
		for _, tag := range open {
			prefix.WriteString(tag.raw)
		}

		for _, m := range htmlTagRe.FindAllStringSubmatch(chunk, -1) {
			name := strings.ToLower(m[1])
			if strings.HasPrefix(m[0], "</") {
				for j := len(open) - 1; j >= 0; j-- {
					if open[j].name == name {
						open = slices.Delete(open, j, j+1)
						break
					}
				}
			} else if !strings.HasSuffix(m[0], "/>") {
				open = append(open, openTag{name: name, raw: m[0]})
			}
		}

		var suffix strings.Builder
		for j := len(open) - 1; j >= 0; j-- {
			suffix.WriteString("</" + open[j].name + ">")
		}

		out[i] = prefix.String() + chunk + suffix.String()
	}

	return out
}
