package downloader

import (
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

var safeID = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func FuzzParseMediaURL(f *testing.F) {
	for _, s := range []string{"abc123XYZ_-", "https://youtu.be/abc123XYZ_-", "https://youtube.com/shorts/abc123XYZ_-/", "https://vm.tiktok.com/ZN8/",
		"https://www.tiktok.com/@a.b/video/1", "https://instagram.com/u/reels/a-b", "https://x.com/u/status/1/photo/2", "--exec=https://youtu.be/abc123XYZ_-"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		src, err := ParseMediaURL(raw)
		if err != nil {
			return
		}
		if !strings.HasPrefix(src.CanonicalURL, "https://") || strings.ContainsAny(src.CanonicalURL, " \n\t\x00") || !safeID.MatchString(src.ID) {
			t.Fatalf("%q: unsafe %+v", raw, src)
		}
		again, err := ParseMediaURL(src.CanonicalURL)
		if err != nil || again != src {
			t.Fatalf("%q: not idempotent: %+v, then %+v %v", raw, src, again, err)
		}
	})
}

func FuzzParseTimecode(f *testing.F) {
	for _, s := range []string{"0", "6:05.9", "1:15:05", "99999999999", "1e300", "nan", "-0", "0x1p4", "1::2"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		ms, err := ParseTimecode(s)
		if err != nil {
			return
		}
		if !(ms >= 0 && ms < math.MaxInt64) {
			t.Fatalf("%q: %v ms out of range", s, ms)
		}
		if ms > 1e12 {
			return
		}
		back, err := ParseTimecode(FormatTimecode(ms))
		if err != nil || math.Abs(back-ms) > 1 {
			t.Fatalf("%q: %v ms became %v (%v)", s, ms, back, err)
		}
	})
}

func FuzzParseRequests(f *testing.F) {
	f.Add("https://youtu.be/abc123XYZ_- 0:10 0:20 ru hq", uint8(2))
	f.Add("--exec=http https://x.com/u/status/1 -q 720", uint8(0))
	f.Add("https://youtube.com/shorts/abc123XYZ_- nodesc", uint8(3))
	f.Fuzz(func(t *testing.T, text string, mode uint8) {
		reqs, err := ParseRequests(strings.Fields(text), Mode(mode%4))
		if err != nil {
			return
		}
		for _, r := range reqs {
			start, end, err := r.Bounds()
			if err != nil || !r.Full() && end <= start {
				t.Fatalf("%q: bad bounds %+v", text, r)
			}
			if _, err := ParseMediaURL(r.URL); err != nil || !strings.HasPrefix(r.URL, "http") {
				t.Fatalf("%q: bad URL %q", text, r.URL)
			}
			if r.SubsLang != "" && !IsValidLangTag(r.SubsLang) || !slices.Contains([]string{"", "720", "720p", "1080", "1080p"}, r.Quality) {
				t.Fatalf("%q: unchecked value %+v", text, r)
			}
		}
		DetectImplicitClips(text)
	})
}

func FuzzCDNRewrite(f *testing.F) {
	f.Add("rr8---sn-abc", "mn=sn-abc,sn-def&fvip=2", "sn-def")
	f.Add("rr1---sn-a", "mn=sn-a,evil.com/x&fvip=@h", "evil.com/x")
	f.Add("rr1---sn-a", "mn=sn-a,sn-b&fvip=.evil.com/", "sn-b")
	f.Fuzz(func(t *testing.T, label, query, target string) {
		raw := []byte(`{"url":` + quote("https://"+label+".googlevideo.com/v?"+query) + `}`)
		for _, c := range extractFallbackCDNs(raw) {
			u, err := url.Parse(c.probeURL)
			if err != nil || u.User != nil || !strings.HasSuffix(u.Host, ".googlevideo.com") || u.Path != "/generate_204" {
				t.Fatalf("probe leaves googlevideo: %q", c.probeURL)
			}
			out, _, err := rewriteInfoJSONCDN(raw, c.cdn)
			if err != nil {
				t.Fatal(err)
			}
			eachFormat(unmarshal(t, out), func(_ map[string]any, u *url.URL) {
				if !strings.HasSuffix(u.Hostname(), ".googlevideo.com") {
					t.Fatalf("rewrite leaves googlevideo: %q", u)
				}
			})
		}
		_, _, _ = rewriteInfoJSONCDN(raw, target)
	})
}

func FuzzSizeBudget(f *testing.F) {
	f.Add(30.0, "192k", 49, false)
	f.Add(1e9, "x", 1, true)
	f.Fuzz(func(t *testing.T, sec float64, audio string, mb int, gif bool) {
		if !(sec >= 0.001 && sec < 1e9) || mb < 1 || mb > 2048 {
			return
		}
		got := calculateBitrateCapKbps(sec, audio, mb, gif)
		if got < 500 || calculateBitrateCapKbps(sec*2, audio, mb, gif) > got {
			t.Fatalf("cap %v is under the floor or grows with duration", got)
		}
		if got > 500 && got*1000*sec > float64(mb)*1024*1024*8 {
			t.Fatalf("video alone exceeds %d MB at %v kbps for %v s", mb, got, sec)
		}
	})
}

func FuzzPostCaptionLimit(f *testing.F) {
	f.Add("🫧a\nb", 3)
	f.Fuzz(func(t *testing.T, s string, limit int) {
		if !utf8.ValidString(s) || limit < 1 || limit > 2000 {
			return
		}
		got := truncateUTF16WithEllipsis(s, limit)
		if !utf8.ValidString(got) || len(utf16.Encode([]rune(got))) > limit {
			t.Fatalf("%q at %d gave %q", s, limit, got)
		}
	})
}
func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func unmarshal(t *testing.T, data []byte) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
