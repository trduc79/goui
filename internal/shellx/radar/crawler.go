package radar

import (
	"sort"
	"time"

	host "goui/internal/radar"
)

// The cadence model lives in the host package; these aliases keep the crawler
// readable without a second definition.
type Cadence = host.Cadence

const (
	Cad5m = host.Cad5m
	Cad1h = host.Cad1h
	Cad1d = host.Cad1d
	Cad1w = host.Cad1w
	Cad1M = host.Cad1M
)

// The crawler decides when each dataset is checked (docs/plan-radar.md 7.1.1).
// One small state machine per dataset, one timer list, and a budget:
//
//	window opens -> expecting (every 5-15m) -> the first complete update
//	             -> arrived (a cheap sweep every 2h until the next window)
//	   late/missed -> overdue (keep checking, more slowly)
//
// The actual feed and probe calls plug into Tick: feeds first, probes only for
// what no feed covers, and when the budget is short the lower priorities are
// dropped.

// CrawlItem is one dataset the crawler watches.
type CrawlItem struct {
	Key      string
	Cadence  Cadence
	Priority int    // higher is checked first
	Feed     string // a shared feed that covers it (adf, dbx, ...), if any
}

// CrawlState is what the crawler knows about one dataset.
type CrawlState struct {
	Key      string
	Cadence  Cadence
	Priority int
	Feed     string
	Next     time.Time
	Arrived  bool // the current period's first complete update was seen
	Overdue  bool
	Checks   int
}

// Check is one probe the crawler asks for.
type Check struct {
	Key     string
	Overdue bool
}

// Crawler is the timer list.
type Crawler struct {
	states map[string]*CrawlState
	loc    *time.Location
	budget int
}

// NewCrawler starts every dataset due at at. budget is the most checks one
// tick may return (default 100).
func NewCrawler(items []CrawlItem, at time.Time, loc *time.Location, budget int) *Crawler {
	if loc == nil {
		loc = time.UTC
	}
	if budget <= 0 {
		budget = 100
	}
	c := &Crawler{states: map[string]*CrawlState{}, loc: loc, budget: budget}
	for _, it := range items {
		c.states[it.Key] = &CrawlState{Key: it.Key, Cadence: it.Cadence, Priority: it.Priority, Feed: it.Feed, Next: at}
	}
	return c
}

// State returns one dataset's state.
func (c *Crawler) State(key string) (CrawlState, bool) {
	st, ok := c.states[key]
	if !ok {
		return CrawlState{}, false
	}
	return *st, true
}

// interval is how long to wait before the next check.
func (c *Crawler) interval(st *CrawlState) time.Duration {
	base := map[string]time.Duration{
		Cad5m: 5 * time.Minute, Cad1h: 10 * time.Minute, Cad1d: 10 * time.Minute,
		Cad1w: 10 * time.Minute, Cad1M: 15 * time.Minute,
	}[st.Cadence.Every]
	if base == 0 {
		base = 10 * time.Minute
	}
	switch {
	case st.Arrived:
		// After the update, only a cheap sweep: a second load or a restatement.
		if st.Cadence.Every == Cad5m || st.Cadence.Every == Cad1h {
			return base
		}
		return 2 * time.Hour
	case st.Overdue:
		if st.Cadence.Every == Cad5m {
			return 5 * time.Minute
		}
		return 30 * time.Minute
	}
	return base
}

// dueStates returns the states due at at, highest priority first (overdue
// first at equal priority, then by key), before the budget is applied.
func (c *Crawler) dueStates(at time.Time) []*CrawlState {
	var due []*CrawlState
	for _, st := range c.states {
		if !st.Next.After(at) {
			due = append(due, st)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].Priority != due[j].Priority {
			return due[i].Priority > due[j].Priority
		}
		if due[i].Overdue != due[j].Overdue {
			return due[i].Overdue
		}
		return due[i].Key < due[j].Key
	})
	return due
}

// Tick returns the checks due at at: the highest priority first, the overdue
// ones before the rest at equal priority, cut to the budget.
func (c *Crawler) Tick(at time.Time) []Check {
	due := c.dueStates(at)
	if len(due) > c.budget {
		due = due[:c.budget]
	}
	out := make([]Check, 0, len(due))
	for _, st := range due {
		out = append(out, Check{Key: st.Key, Overdue: st.Overdue})
		st.Checks++
		st.Next = at.Add(c.interval(st))
	}
	return out
}

// TickWithFeeds decides one tick with the shared feeds: a feed is read when the
// fastest interval of its due datasets says it is due, and the datasets it
// covers are not probed one by one while it is read (a feed call answers all of
// them). It returns the feeds to read and the individual probes to run.
func (c *Crawler) TickWithFeeds(at time.Time, feeds *Feeds) (read []string, probes []Check) {
	due := c.dueStates(at)
	need := map[string]time.Duration{}
	for _, st := range due {
		if st.Feed == "" {
			continue
		}
		d := c.interval(st)
		if cur, ok := need[st.Feed]; !ok || d < cur {
			need[st.Feed] = d
		}
	}
	for name, every := range need {
		if feeds.Due(name, every, at) {
			read = append(read, name)
		}
	}
	sort.Strings(read)
	isRead := map[string]bool{}
	for _, n := range read {
		isRead[n] = true
	}
	for _, st := range due {
		if st.Feed != "" && isRead[st.Feed] {
			st.Next = at.Add(c.interval(st)) // checked by the feed
			continue
		}
		if len(probes) >= c.budget {
			break
		}
		probes = append(probes, Check{Key: st.Key, Overdue: st.Overdue})
		st.Checks++
		st.Next = at.Add(c.interval(st))
	}
	return read, probes
}

// Seen records the first complete update: the dataset short-circuits to the
// slow sweep and the next fast check waits for a new Window.
func (c *Crawler) Seen(key string, at time.Time) {
	if st := c.states[key]; st != nil {
		st.Arrived, st.Overdue = true, false
		st.Next = at.Add(c.interval(st))
	}
}

// Overdue records that the period is late or missed: keep checking, slower.
func (c *Crawler) Overdue(key string, at time.Time) {
	if st := c.states[key]; st != nil {
		st.Overdue = true
		st.Next = at.Add(c.interval(st))
	}
}

// Window opens the next period's window (the caller decides it from the
// cadence and the commitment): the dataset is due right away again.
func (c *Crawler) Window(key string, at time.Time) {
	if st := c.states[key]; st != nil {
		st.Arrived, st.Overdue = false, false
		st.Next = at
	}
}
