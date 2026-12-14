package workbench

import (
	"strings"
	"testing"
	"time"
)

func TestReadMarketEventsKeepsSourceAndDistinguishesReports(t *testing.T) {
	const rss = `<rss><channel>
		<item><title>Rate hike rumors - Example News</title><link>https://example.com/current</link>
		<pubDate>Fri, 04 Dec 2026 16:00:00 +0900</pubDate><source>Example News</source></item>
		<item><title>Old headline</title><link>https://example.com/old</link>
		<pubDate>Fri, 20 Nov 2026 16:00:00 GMT</pubDate><source>Example News</source></item>
		<item><title>Invalid link</title><link>javascript:test</link>
		<pubDate>Fri, 04 Dec 2026 16:00:00 GMT</pubDate><source>Example News</source></item>
	</channel></rss>`
	now := time.Date(2026, time.December, 6, 0, 0, 0, 0, time.UTC)
	reported, err := readMarketEvents(strings.NewReader(rss), marketEventFeed{topic: "rates"}, now)
	if err != nil || len(reported) != 1 || reported[0].Kind != "unconfirmed" || reported[0].Title != "Rate hike rumors" ||
		reported[0].Source != "Example News" || reported[0].PublishedAt.Hour() != 7 {
		t.Fatalf("unexpected reports: %+v (%v)", reported, err)
	}
	feed := marketEventFeed{source: "央行", topic: "rates", keywords: []string{"rate hike"}}
	official, err := readMarketEvents(strings.NewReader(rss), feed, now)
	if err != nil || len(official) != 1 || official[0].Kind != "official" || official[0].Source != "央行" {
		t.Fatalf("unexpected announcements: %+v (%v)", official, err)
	}
}
