package downloader

import (
	"errors"
	"fmt"
	"strings"

	"context"
)

type userError string

func (e userError) Error() string { return string(e) }

const (
	errNeedCookies       userError = "YouTube requires authentication from this server. Add youtube.com cookies in the web panel and try again."
	errNoJSRuntime       userError = "No JavaScript runtime (deno/node) available for yt-dlp. Rebuild the image: docker compose build."
	errSubsNotServed     userError = "Subtitles exist for this video, but YouTube failed to serve them. Please try again later."
	errNoSubtitles       userError = "This video has no subtitles."
	errCookiesExpired    userError = "Cookies expired or revoked by YouTube. Export fresh cookies and update them in the web panel."
	errNeedXCookies      userError = "X shows this post only to signed-in users. Add x.com cookies in the web panel and try again."
	errNeedTikTokCookies userError = "TikTok shows this post only to signed-in users. Add tiktok.com cookies in the web panel and try again."
	errPrivate           userError = "Video is private or members-only. Cookies from an authorized account are required."
	errUnavailable       userError = "Video is unavailable or removed."
	errRateLimited       userError = "YouTube rate limit reached. Please try again later."
	errTranslation       userError = "Subtitle translation failed. Please try again later or choose another interval."
	errVideoServerDown   userError = "YouTube's video server did not respond. Please try again later."
	errNoTweet           userError = "no data from X: the post is deleted or hidden"
	errEmptyPost         userError = "post has no photos or videos"
)

var knownFailures = []struct {
	text  string
	cause userError
}{
	{"not a bot", errNeedCookies},
	{"No supported JavaScript runtime", errNoJSRuntime},
	{"Did not get any data blocks", errSubsNotServed},
	{"The page needs to be reloaded", errCookiesExpired},
	{"NSFW tweet requires authentication", errNeedXCookies},
	{"protected tweet", errNeedXCookies},
	{"This post may not be comfortable for some audiences", errNeedTikTokCookies},
	{"Private video", errPrivate},
	{"members-only", errPrivate},
	{"Join this channel", errPrivate},
	{"Video unavailable", errUnavailable},
	{"removed by the uploader", errUnavailable},
	{"Too Many Requests", errRateLimited},
	{"HTTP 429", errRateLimited},
}

type ytdlpError struct {
	err    error
	output string
	cause  error
}

func newYTDLPError(err error, output string) *ytdlpError {
	e := &ytdlpError{err: err, output: strings.TrimSpace(output)}
	for _, f := range knownFailures {
		if strings.Contains(output, f.text) {
			e.cause = f.cause
			return e
		}
	}
	if isGooglevideoNetworkError(errors.New(output)) {
		e.cause = errVideoServerDown
	}
	return e
}

func (e *ytdlpError) Error() string {
	return fmt.Sprintf("yt-dlp failed: %v: %s", e.err, truncate(e.output, 2000))
}

func (e *ytdlpError) Unwrap() []error {
	if e.cause == nil {
		return []error{e.err}
	}
	return []error{e.err, e.cause}
}

func userMessage(err error) string {
	if known, ok := errors.AsType[userError](err); ok {
		return known.Error()
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "Download cancelled."
	case errors.Is(err, context.DeadlineExceeded):
		return "Download timed out. Try again later."
	case errors.Is(err, errIncompleteStream):
		return "The video download was incomplete. Try again later."
	}
	return "Media processing failed. Try again later or choose a shorter interval."
}

func permanent(err error) bool {
	known, ok := errors.AsType[userError](err)
	return ok && known != errVideoServerDown && known != errSubsNotServed
}
