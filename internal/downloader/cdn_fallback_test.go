package downloader

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsGooglevideoNetworkError(t *testing.T) {
	require.False(t, isGooglevideoNetworkError(nil))
	require.False(t, isGooglevideoNetworkError(errors.New("Sign in to confirm you're not a bot")))
	require.False(t, isGooglevideoNetworkError(errors.New("HTTPSConnectionPool(host='example.com'): Read timed out")))
	require.True(t, isGooglevideoNetworkError(errors.New("ERROR: [download] Got error: HTTPSConnectionPool(host='rr4---sn-jvhnu5g-n8vr.googlevideo.com', port=443): Read timed out. (read timeout=20.0). Giving up after 5 retries")))
	require.True(t, isGooglevideoNetworkError(errors.New("Error opening input: End of file\nError opening input file https://rr8---sn-jvhnu5g-n8vk.googlevideo.com/videoplayback")))
}

func TestExtractAndRewriteFallbackCDNs(t *testing.T) {
	info := map[string]any{
		"id": "ZF3qIIPxr5E",
		"formats": []any{
			map[string]any{
				"format_id": "401",
				"url":       "https://rr4---sn-jvhnu5g-n8vr.googlevideo.com/videoplayback?itag=401&mn=sn-jvhnu5g-n8vr%2Csn-aj5goc-5j%2Csn-gxuo03g-3c2s&sig=abc",
			},
			map[string]any{
				"format_id": "251",
				"url":       "https://rr5---sn-jvhnu5g-n8vr.googlevideo.com/videoplayback?itag=251&mn=sn-jvhnu5g-n8vr%2Csn-aj5goc-5j&sig=def",
			},
			map[string]any{
				"format_id": "312",
				"url":       "https://manifest.googlevideo.com/api/manifest/hls_playlist/foo.m3u8",
			},
		},
	}
	raw, err := json.Marshal(info)
	require.NoError(t, err)

	candidates := extractFallbackCDNs(raw)
	require.Len(t, candidates, 2)
	require.Equal(t, "sn-aj5goc-5j", candidates[0].cdn)
	require.Equal(t, "https://rr4---sn-aj5goc-5j.googlevideo.com/generate_204", candidates[0].probeURL)
	require.Equal(t, "sn-gxuo03g-3c2s", candidates[1].cdn)

	rewritten, count, err := rewriteInfoJSONCDN(raw, "sn-aj5goc-5j")
	require.NoError(t, err)
	require.Equal(t, 2, count)

	var out map[string]any
	require.NoError(t, json.Unmarshal(rewritten, &out))
	formats := out["formats"].([]any)
	require.Contains(t, formats[0].(map[string]any)["url"], "https://rr4---sn-aj5goc-5j.googlevideo.com/videoplayback")
	require.Contains(t, formats[1].(map[string]any)["url"], "https://rr5---sn-aj5goc-5j.googlevideo.com/videoplayback")
	require.Equal(t, "https://manifest.googlevideo.com/api/manifest/hls_playlist/foo.m3u8", formats[2].(map[string]any)["url"])

	// Rewriting to a CDN not present in a format's mn= only updates matching formats.
	rewritten2, count2, err := rewriteInfoJSONCDN(raw, "sn-gxuo03g-3c2s")
	require.NoError(t, err)
	require.Equal(t, 1, count2)
	var out2 map[string]any
	require.NoError(t, json.Unmarshal(rewritten2, &out2))
	formats2 := out2["formats"].([]any)
	require.Contains(t, formats2[0].(map[string]any)["url"], "https://rr4---sn-gxuo03g-3c2s.googlevideo.com/videoplayback")
	require.Contains(t, formats2[1].(map[string]any)["url"], "https://rr5---sn-jvhnu5g-n8vr.googlevideo.com/videoplayback")
}

func TestFallbackCDNUsesFvip(t *testing.T) {
	raw := []byte(`{"url":"https://rr8---sn-jvhnu5g-n8vk.googlevideo.com/videoplayback?mn=sn-jvhnu5g-n8vk%2Csn-i5heen7z&mvi=8&fvip=2"}`)

	candidates := extractFallbackCDNs(raw)
	require.Equal(t, []cdnCandidate{{cdn: "sn-i5heen7z", probeURL: "https://rr2---sn-i5heen7z.googlevideo.com/generate_204"}}, candidates)

	rewritten, n, err := rewriteInfoJSONCDN(raw, "sn-i5heen7z")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Contains(t, string(rewritten), "https://rr2---sn-i5heen7z.googlevideo.com/videoplayback")
}
