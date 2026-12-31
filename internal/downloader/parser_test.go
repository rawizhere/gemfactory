package downloader

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseRequestsBasic(t *testing.T) {
	reqs, err := ParseRequests([]string{"https://www.youtube.com/watch?v=X56FLo6qslE", "0:26", "0:32"}, ModeSubs)
	require.NoError(t, err)
	require.Equal(t, "https://www.youtube.com/watch?v=X56FLo6qslE", reqs[0].URL)
	require.Len(t, reqs, 1)
	require.Equal(t, "0:26", reqs[0].Start)
	require.Equal(t, "0:32", reqs[0].End)
	require.Equal(t, "en", reqs[0].SubsLang, "/subs defaults to English")
	require.False(t, reqs[0].HQ, "unexpected flags: %+v", reqs)
	require.False(t, reqs[0].GIF)
	require.False(t, reqs[0].Shorts)
}

func TestParseRequestsMultipleIntervalsAndLang(t *testing.T) {
	reqs, err := ParseRequests([]string{
		"https://www.youtube.com/watch?v=r0u5URS3VXE",
		"4:00", "4:01", "4:02", "4:04", "ru",
	}, ModeSubs)
	require.NoError(t, err)
	require.Len(t, reqs, 2, "intervals = %+v", reqs)
	require.Equal(t, "4:00", reqs[0].Start, "intervals = %+v", reqs)
	require.Equal(t, "4:01", reqs[0].End, "intervals = %+v", reqs)
	require.Equal(t, "4:02", reqs[1].Start, "intervals = %+v", reqs)
	require.Equal(t, "4:04", reqs[1].End, "intervals = %+v", reqs)
	require.Equal(t, "ru", reqs[0].SubsLang)
}

func TestParseRequestsSecondsMsAndFlags(t *testing.T) {
	reqs, err := ParseRequests([]string{
		"https://youtu.be/DaLioUGhHZo", "855.44", "872.40", "hq", "meta",
	}, ModeSubs)
	require.NoError(t, err)
	require.True(t, reqs[0].HQ, "flags not parsed: %+v", reqs)
	require.Equal(t, "en", reqs[0].SubsLang, "meta is an ignored flag, not a language")
	require.Equal(t, "855.44", reqs[0].Start, "intervals = %+v", reqs)
	require.Equal(t, "872.40", reqs[0].End, "intervals = %+v", reqs)
}

func TestParseRequestsQualityFlags(t *testing.T) {
	for _, flag := range []string{"720p", "-720p", "-720", "720"} {
		reqs, err := ParseRequests([]string{"https://youtu.be/DaLioUGhHZo", "0:10", "0:20", flag}, ModeSubs)
		require.NoError(t, err, "flag %s", flag)
		require.Equal(t, "720p", reqs[0].Quality, "flag %s", flag)
	}

	reqs, err := ParseRequests([]string{"https://youtu.be/DaLioUGhHZo", "-q", "720", "0:10", "0:20"}, ModeSubs)
	require.NoError(t, err)
	require.Equal(t, "720", reqs[0].Quality)
}

func TestParseRequestsNoDesc(t *testing.T) {
	reqs, err := ParseRequests([]string{"https://www.tiktok.com/@u/video/123", "nodesc"}, ModeClip)
	require.NoError(t, err)
	require.True(t, reqs[0].NoDesc, "nodesc not parsed: %+v", reqs)
	require.True(t, reqs[0].Shorts)
}

func TestDirectRequest(t *testing.T) {
	const url = "https://www.youtube.com/shorts/abc123XYZ_-"
	require.Equal(t, ClipRequest{URL: url, Shorts: true, HQ: true, NoDesc: true}, DirectRequest(url, url+" hq nodesc 720p"))
	require.Equal(t, ClipRequest{URL: url, Shorts: true}, DirectRequest(url, url))
}

func TestDirectRequestCaptionLang(t *testing.T) {
	const url = "https://x.com/u/status/1"
	for text, want := range map[string]string{
		url + " en":           "en",
		url + " RU":           "ru",
		url + " hq en":        "en",
		url + "\nru":          "ru",
		url + " ru nodesc":    "",
		url + " kr":           "",
		url + " no":           "",
		url + " so cute":      "",
		"hi " + url:           "",
		"en " + url:           "",
		"look " + url + " en": "",
		url + " en 720p":      "",
		url + " en nollm":     "",
	} {
		require.Equal(t, want, DirectRequest(url, text).CaptionLang, "message %q", text)
	}
	const insta = "https://www.instagram.com/p/ABC123/"
	require.Empty(t, DirectRequest(insta, insta+" en").CaptionLang, "only tweets are translated")
}

func TestParseRequestsModes(t *testing.T) {
	args := []string{"https://youtu.be/DaLioUGhHZo", "0:10", "0:20", "ru", "nollm"}
	want := ClipRequest{URL: args[0], Start: "0:10", End: "0:20"}
	for mode, change := range map[Mode]func(*ClipRequest){
		ModeClip:  func(*ClipRequest) {},
		ModeGIF:   func(r *ClipRequest) { r.GIF = true },
		ModeAudio: func(r *ClipRequest) { r.AudioOnly = true },
		ModeSubs:  func(r *ClipRequest) { r.SubsLang, r.SubsNoLLM = "ru", true },
	} {
		expected := want
		change(&expected)
		reqs, err := ParseRequests(args, mode)
		require.NoError(t, err)
		require.Equal(t, []ClipRequest{expected}, reqs, "mode %d", mode)
	}
}

func TestParseRequestsShorts(t *testing.T) {
	reqs, err := ParseRequests([]string{"https://www.youtube.com/shorts/abc123XYZ_-"}, ModeClip)
	require.NoError(t, err)
	require.True(t, reqs[0].Shorts, "shorts URL not detected")
	require.Len(t, reqs, 1, "expected 1 empty interval for full short, got %+v", reqs)
	require.Empty(t, reqs[0].Start, "expected 1 empty interval for full short, got %+v", reqs)

	_, err = ParseRequests([]string{"https://www.youtube.com/shorts/abc123XYZ_-"}, ModeSubs)
	require.ErrorContains(t, err, "require start and end times")
	_, err = ParseRequests([]string{"https://www.youtube.com/shorts/abc123XYZ_-"}, ModeGIF)
	require.ErrorContains(t, err, "require start and end times")
}

func TestParseRequestsShortsWithIntervals(t *testing.T) {
	reqs, err := ParseRequests([]string{"https://www.youtube.com/shorts/abc123XYZ_-", "0:10", "0:25"}, ModeSubs)
	require.NoError(t, err)
	require.False(t, reqs[0].Shorts, "expected Shorts to be false when intervals are provided")
	require.Len(t, reqs, 1, "expected 1 interval (0:10 - 0:25), got %+v", reqs)
	require.Equal(t, "0:10", reqs[0].Start, "expected 1 interval (0:10 - 0:25), got %+v", reqs)
	require.Equal(t, "0:25", reqs[0].End, "expected 1 interval (0:10 - 0:25), got %+v", reqs)
}

func TestParseRequestsTikTok(t *testing.T) {
	reqs, err := ParseRequests([]string{"https://www.tiktok.com/@user/video/7123456789012345678"}, ModeClip)
	require.NoError(t, err)
	require.True(t, reqs[0].Shorts, "tiktok URL not detected as direct full video")
	require.Len(t, reqs, 1, "expected 1 empty interval for full tiktok video, got %+v", reqs)
	require.Empty(t, reqs[0].Start, "expected 1 empty interval for full tiktok video, got %+v", reqs)

	_, err = ParseRequests([]string{"https://www.tiktok.com/@user/video/7123456789012345678"}, ModeSubs)
	require.ErrorContains(t, err, "require start and end times")
}

func TestParseRequestsIgnoresExtraURLTokens(t *testing.T) {
	reqs, err := ParseRequests([]string{
		"https://www.youtube.com/watch?v=VFrd1c8IrmA",
		"(https://www.youtube.com/watch?v=VFrd1c8IrmA&t=53)",
		"0:53.6", "1:01", "(https://youtu.be/VFrd1c8IrmA?t=61)",
	}, ModeSubs)
	require.NoError(t, err)
	require.Equal(t, "https://www.youtube.com/watch?v=VFrd1c8IrmA", reqs[0].URL)
	require.Len(t, reqs, 1, "intervals = %+v", reqs)
	require.Equal(t, "0:53.6", reqs[0].Start, "intervals = %+v", reqs)
	require.Equal(t, "1:01", reqs[0].End, "intervals = %+v", reqs)
}

func TestParseRequestsErrors(t *testing.T) {
	cases := [][]string{
		{"0:26", "0:32"},                        // no url
		{"https://youtu.be/x", "5"},             // odd timecode count
		{"https://youtu.be/x"},                  // no intervals
		{"https://youtu.be/x", "0:32", "0:26"},  // end before start
		{"https://youtu.be/x", "bad 0:30 junk"}, // no valid pairs
	}
	for i, args := range cases {
		_, err := ParseRequests(args, ModeSubs)
		require.Error(t, err, "case %d: expected error for %v", i, args)
	}
}

func TestDetectImplicitClipsSingleVideo(t *testing.T) {
	text := "https://www.youtube.com/watch?v=X56FLo6qslE 0:26 0:32 (https://youtube.com/watch?v=X56FLo6qslE&t=26)"
	cmds := DetectImplicitClips(text)
	require.Len(t, cmds, 1)
	require.Equal(t, "https://www.youtube.com/watch?v=X56FLo6qslE", cmds[0].URL)
	require.Equal(t, "0:26", cmds[0].Start)
	require.Equal(t, "0:32", cmds[0].End)
	require.Empty(t, cmds[0].SubsLang)
}

func TestDetectImplicitClipsTwoVideosWithLang(t *testing.T) {
	text := "https://www.youtube.com/watch?v=mJ2yfsz1Tto 7:26 (https://youtube.com/watch?v=mJ2yfsz1Tto&t=446) 9:13 (https://youtube.com/watch?v=mJ2yfsz1Tto&t=553)\n" +
		"https://www.youtube.com/watch?v=GcgUKMU3yzw 10:28 (https://youtube.com/watch?v=GcgUKMU3yzw&t=628) 10:33 (https://youtube.com/watch?v=GcgUKMU3yzw&t=633) ru"
	cmds := DetectImplicitClips(text)
	require.Len(t, cmds, 2)
	require.Equal(t, "https://www.youtube.com/watch?v=mJ2yfsz1Tto", cmds[0].URL)
	require.Equal(t, "7:26", cmds[0].Start)
	require.Equal(t, "9:13", cmds[0].End)
	require.Equal(t, "https://www.youtube.com/watch?v=GcgUKMU3yzw", cmds[1].URL)
	require.Equal(t, "10:28", cmds[1].Start)
	require.Equal(t, "10:33", cmds[1].End)
	for _, c := range cmds {
		require.Equal(t, "ru", c.SubsLang, "lang must apply to every job: %+v", c)
	}
}

func TestNoAndIDAreLanguagesOnlyInCommands(t *testing.T) {
	const url = "https://youtu.be/DaLioUGhHZo"
	for text, want := range map[string]string{
		"no " + url + " 0:10 0:20": "",
		url + " no 0:10 0:20":      "",
		url + " 0:10 0:20 No":      "",
		url + " 0:10 0:20 id":      "",
		url + " no 0:10 0:20 ru":   "ru",
		url + " 0:10 0:20 id-ID":   "id-ID",
	} {
		reqs := DetectImplicitClips(text)
		require.Len(t, reqs, 1, text)
		require.Equal(t, want, reqs[0].SubsLang, text)
	}
	for _, lang := range []string{"no", "id"} {
		reqs, err := ParseRequests([]string{url, "0:10", "0:20", lang}, ModeSubs)
		require.NoError(t, err)
		require.Equal(t, lang, reqs[0].SubsLang)
	}
}

func TestDetectImplicitClipsFlags(t *testing.T) {
	cmds := DetectImplicitClips("https://youtu.be/DaLioUGhHZo 0:10 0:20 hq 720p")
	require.Len(t, cmds, 1)
	require.True(t, cmds[0].HQ)
	require.Equal(t, "720p", cmds[0].Quality)
}

func TestDetectImplicitClipsIgnoresLinksInParentheses(t *testing.T) {
	reqs := DetectImplicitClips("https://youtu.be/DaLioUGhHZo 0:10 0:20 (from https://youtu.be/AAAAAAAAAAA 1:00)")
	require.Len(t, reqs, 1)
	require.Equal(t, "0:20", reqs[0].End)
}

func TestDetectImplicitClipsRejections(t *testing.T) {
	cases := []string{
		"https://www.youtube.com/watch?v=X56FLo6qslE",                      // plain URL, no timings
		"https://youtu.be/x 0:10",                                          // odd timecode count
		"https://youtu.be/x 0:32 0:26",                                     // end before start
		"/clip https://youtu.be/x 0:10 0:20",                               // explicit command
		"https://www.tiktok.com/@user/video/7123456789012345678 0:10 0:20", // non-YouTube URL
		"https://www.youtube.com/shorts/abc123XYZ_-",                       // bare shorts goes to direct download
		"", // empty
	}
	for i, text := range cases {
		require.Nil(t, DetectImplicitClips(text), "case %d: expected nil for %q", i, text)
	}
}

func TestYTDLPProgressRegex(t *testing.T) {
	line := "[download]  45.2% of ~  25.40MiB at   4.12MiB/s ETA 00:03"
	m := ytDlpProgressRe.FindStringSubmatch(line)
	require.GreaterOrEqual(t, len(m), 5, "expected at least 5 matches, got %d", len(m))
	require.Equal(t, "45.2", m[1], "pct mismatch")
	require.Equal(t, "25.40MiB", m[2], "size mismatch")
	require.Equal(t, "4.12MiB/s", m[3], "speed mismatch")
	require.Equal(t, "00:03", m[4], "eta mismatch")
}

func TestFFmpegProgressRegex(t *testing.T) {
	outTimeLine := "out_time_us=4000000"
	m := ffmpegOutTimeRe.FindStringSubmatch(outTimeLine)
	require.GreaterOrEqual(t, len(m), 2, "out_time_us match failed: %+v", m)
	require.Equal(t, "4000000", m[1], "out_time_us match failed: %+v", m)

	speedLine := "speed= 2.45x"
	sm := ffmpegSpeedRe.FindStringSubmatch(speedLine)
	require.GreaterOrEqual(t, len(sm), 2, "speed match failed: %+v", sm)
	require.Equal(t, "2.45x", sm[1], "speed match failed: %+v", sm)

	sectionLine := "frame=  150 fps=0.0 q=-1.0 size=    2048kB time=00:00:06.00 bitrate=2796.2kbits/s speed=11.8x"
	tm := ffmpegSectionTimeRe.FindStringSubmatch(sectionLine)
	require.GreaterOrEqual(t, len(tm), 2, "section time match failed: %+v", tm)
	require.Equal(t, "00:00:06.00", tm[1], "section time match failed: %+v", tm)

	sm2 := ffmpegSectionSizeRe.FindStringSubmatch(sectionLine)
	require.GreaterOrEqual(t, len(sm2), 2, "section size match failed: %+v", sm2)
	require.Equal(t, "2048kB", sm2[1], "section size match failed: %+v", sm2)

	spm := ffmpegSectionSpeedRe.FindStringSubmatch(sectionLine)
	require.GreaterOrEqual(t, len(spm), 2, "section speed match failed: %+v", spm)
	require.Equal(t, "11.8x", spm[1], "section speed match failed: %+v", spm)
}

func TestParseTimecode(t *testing.T) {
	cases := []struct {
		in   string
		want float64
	}{
		{"6:05.9", 365900},
		{"00:06:05.9", 365900},
		{"10", 10000},
		{"59.999", 59999},
		{"1:00", 60000},
		{"1:15:05", 4505000},
		{"0:0:05.277", 5277},
		{"01:00:00.000", 3600000},
	}
	for _, c := range cases {
		got, err := ParseTimecode(c.in)
		require.NoError(t, err, "ParseTimecode(%q)", c.in)
		require.LessOrEqual(t, math.Abs(got-c.want), 0.001,
			"ParseTimecode(%q) = %v ms, want %v ms", c.in, got, c.want)
	}
}

func TestParseTimecodeErrors(t *testing.T) {
	for _, in := range []string{"", "abc", "1:2:3:4", "-5", "1:", "1:-2"} {
		_, err := ParseTimecode(in)
		require.Error(t, err, "ParseTimecode(%q) expected error, got none", in)
	}
}

func TestFormatTimecode(t *testing.T) {
	require.Equal(t, "00:06:05.900", FormatTimecode(365900))
}

func TestFileNameWithTimecode(t *testing.T) {
	require.Equal(t, "dQw4w9WgXcQ_000605-900-000616-100", fileNameWithTimecodeVariant("dQw4w9WgXcQ", 365900, 376100, ""))
}

func TestFormatHumanSize(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"7168kB", "7.0 MB"},
		{"7168KiB", "7.0 MB"},
		{"512kB", "512 KB"},
		{"25.40MiB", "25.4 MB"},
		{"1024MiB", "1.0 GB"},
		{"", ""},
	}
	for _, c := range cases {
		require.Equal(t, c.want, FormatHumanSize(c.in), "FormatHumanSize(%q)", c.in)
	}
}

func TestVariantSuffixQuality(t *testing.T) {
	req1080 := ClipRequest{Quality: "1080p"}
	require.Equal(t, "", variantSuffix(req1080))

	req720 := ClipRequest{Quality: "720p"}
	require.Equal(t, "-720p", variantSuffix(req720))

	req720Raw := ClipRequest{Quality: "720"}
	require.Equal(t, "-720", variantSuffix(req720Raw))

	req720Subs := ClipRequest{Quality: "720p", SubsLang: "ru"}
	require.Equal(t, "-720p-ru", variantSuffix(req720Subs))

	reqHQ := ClipRequest{HQ: true, Quality: "720p"}
	require.Equal(t, "-hq", variantSuffix(reqHQ))
}

func TestParseRequestsRejectsOptionAsURL(t *testing.T) {
	for _, arg := range []string{
		"--update-to=httpevil/r@youtu.be/AAAAAAAAAAA",
		"--exec=id;#https://youtu.be/AAAAAAAAAAA",
	} {
		_, err := ParseRequests([]string{arg, "0:01", "0:05"}, ModeSubs)
		require.Error(t, err, arg)
	}
}

func TestParseRequestsTakesOnlyAnHTTPPrefixedURL(t *testing.T) {
	const url = "https://youtu.be/AAAAAAAAAAA"
	reqs, err := ParseRequests([]string{"--opt=https://youtu.be/BBBBBBBBBBB", url, "0:01", "0:05"}, ModeClip)
	require.NoError(t, err)
	require.Equal(t, url, reqs[0].URL)
}

func TestParseRequestsAudioWithoutTimecodes(t *testing.T) {
	const url = "https://youtu.be/AAAAAAAAAAA"
	reqs, err := ParseRequests([]string{url}, ModeAudio)
	require.NoError(t, err)
	require.Equal(t, []ClipRequest{{URL: url, AudioOnly: true}}, reqs)

	_, err = ParseRequests([]string{url}, ModeClip)
	require.Error(t, err, "/clip still needs timecodes")
}

func TestCheckFullAudioLength(t *testing.T) {
	const limit = 49 << 20
	require.NoError(t, checkFullAudioLength(240, limit))
	require.ErrorContains(t, checkFullAudioLength(3*3600, limit), "is too long")
	require.Error(t, checkFullAudioLength(0, limit))
}
