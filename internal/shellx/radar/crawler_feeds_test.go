package radar

import (
	"fmt"
	"testing"
	"time"
)

func TestCrawlerFeeds(t *testing.T) {
	loc := time.UTC
	t0 := time.Date(2026, 12, 21, 4, 0, 0, 0, loc)
	c := NewCrawler([]CrawlItem{
		{Key: "a", Cadence: Cadence{Every: Cad1d}, Priority: 3, Feed: "adf"},
		{Key: "b", Cadence: Cadence{Every: Cad1d}, Priority: 2, Feed: "adf"},
		{Key: "c", Cadence: Cadence{Every: Cad1d}, Priority: 1},
	}, t0, loc, 10)
	feeds := NewFeeds()

	// The feed is read once and covers a and b; only c is probed.
	read, probes := c.TickWithFeeds(t0, feeds)
	if fmt.Sprint(read) != "[adf]" || len(probes) != 1 || probes[0].Key != "c" {
		t.Fatalf("first = %v, %v", read, probes)
	}
	feeds.Advance("adf", "cur1", t0)

	// A minute later nothing is due.
	if read, probes := c.TickWithFeeds(t0.Add(time.Minute), feeds); len(read) != 0 || len(probes) != 0 {
		t.Errorf("early = %v, %v", read, probes)
	}
	// Ten minutes later a and b are due again and so is the feed.
	if read, probes := c.TickWithFeeds(t0.Add(10*time.Minute), feeds); fmt.Sprint(read) != "[adf]" || len(probes) != 1 || probes[0].Key != "c" {
		t.Errorf("after 10m = %v, %v", read, probes)
	}
	// The feed was read one minute ago in its own time: not due yet, so its
	// datasets fall back to individual probes.
	feeds.Advance("adf", "cur2", t0.Add(19*time.Minute))
	if read, probes := c.TickWithFeeds(t0.Add(20*time.Minute), feeds); len(read) != 0 || len(probes) != 3 {
		t.Errorf("feed not due = %v, %v", read, probes)
	}
}
