package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSyndicationCandidates(t *testing.T) {
	for name, doc := range map[string]string{
		"RSS": `<rss version="2.0"><channel>
            <item><title>Missing code</title><link>https://example.invalid/test-999</link></item>
            <item><title>test-111 test-222</title></item>
            <item><title>test-333 https://example.invalid/</title></item>
            <item><title>test-123 1080p</title>
                <description><![CDATA[Sun & Moon]]></description>
                <category>Drama</category>
                <link>https://example.invalid/test-456</link>
            </item>
        </channel></rss>`,
		"Atom": `<feed xmlns="http://www.w3.org/2005/Atom">
            <entry><title>test-123 1080p</title>
                <summary>Sun &amp; Moon</summary>
                <category term="Drama"/>
                <link href="https://example.invalid/test-456"/>
            </entry>
        </feed>`,
	} {
		t.Run(name, func(t *testing.T) {
			data, err := syndicationJSON([]byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte("example.invalid")) {
				t.Fatal("link leaked into candidate JSON")
			}
			var got []feedCandidate
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("got %d candidates, want 1", len(got))
			}
			c := got[0]
			if c.Code != "TEST-123" || c.Height != 1080 || c.Plot != "Sun & Moon" || len(c.Genres) != 1 || c.Genres[0] != "Drama" {
				t.Fatalf("unexpected candidate: %+v", c)
			}
		})
	}
}

func TestSyndicationRejectsInvalidFeeds(t *testing.T) {
	const start = `<rss version="2.0"><channel><item><title>test-123</title>`
	const end = "</item></channel></rss>"
	for name, doc := range map[string]string{
		"unusable":       `<rss version="2.0"><channel><item><title>No code</title></item></channel></rss>`,
		"malformed":      start + "</channel></rss>",
		"doctype":        "<!DOCTYPE rss>" + start + end,
		"second root":    start + end + "<extra/>",
		"deep extension": start + strings.Repeat("<x>", 512) + strings.Repeat("</x>", 512) + end,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := syndicationJSON([]byte(doc)); err == nil {
				t.Fatal("accepted invalid feed")
			}
		})
	}
}
