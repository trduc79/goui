package radar

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// WatchEvent is the helper's numbered, redacted events.jsonl record. The
// helper package imports radar, so the host keeps the wire shape here.
type WatchEvent struct {
	Seq  int64     `json:"seq"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	Ref  string    `json:"ref,omitempty"`
	Line string    `json:"line,omitempty"`
}

type watchPacket struct {
	Run      string   `json:"run"`
	Pipeline string   `json:"pipeline"`
	State    string   `json:"state"`
	Chain    []string `json:"chain"`
	Category string   `json:"cat"`
	Sig      string   `json:"sig"`
	Message  string   `json:"msg"`
	Out      string   `json:"out"`
}

type watchMap struct {
	Kind string `json:"kind"`
	Row  MapRow `json:"row"`
}

type ingestCursor struct {
	Source    string    `json:"source"`
	Seq       int64     `json:"seq"`
	Run       string    `json:"run,omitempty"`
	State     string    `json:"state,omitempty"`
	Heartbeat time.Time `json:"heartbeat,omitempty"`
}

// EventIngest is the host's acknowledged position for each helper and the
// latest state of every top-level run. Both are replayed from the host log.
type EventIngest struct {
	cursors    map[string]int64
	runs       map[string]string
	heartbeats map[string]time.Time
}

func LoadEventIngest(st *Store) (*EventIngest, error) {
	in := &EventIngest{cursors: map[string]int64{}, runs: map[string]string{},
		heartbeats: map[string]time.Time{}}
	err := st.Replay("radar-ingest", func(line []byte) error {
		var record ingestCursor
		if err := json.Unmarshal(line, &record); err != nil {
			return err
		}
		if record.Source == "" || record.Seq <= in.cursors[record.Source] {
			return fmt.Errorf("radar-ingest: invalid source or sequence")
		}
		in.cursors[record.Source] = record.Seq
		if record.Run != "" {
			in.runs[record.Run] = record.State
		}
		if record.Heartbeat.After(in.heartbeats[record.Source]) {
			in.heartbeats[record.Source] = record.Heartbeat
		}
		return nil
	})
	return in, err
}

var radarSource = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var ErrInvalidEventBatch = errors.New("invalid Radar event batch")

type EventReceipt struct {
	Upto     int64 `json:"upto"`
	Accepted int   `json:"accepted"`
	Ignored  int   `json:"ignored"`
}

func validWatchEvent(e WatchEvent) (watchPacket, error) {
	if e.Seq <= 0 || e.At.IsZero() || len(e.Ref) > 128 || len(e.Line) > 1300 {
		return watchPacket{}, fmt.Errorf("event %d: invalid sequence, time or size", e.Seq)
	}
	switch e.Kind {
	case "packet":
		var p watchPacket
		if err := json.Unmarshal([]byte(e.Line), &p); err != nil {
			return p, fmt.Errorf("event %d: packet: %w", e.Seq, err)
		}
		if e.Ref == "" || p.Run != e.Ref || p.Pipeline == "" ||
			(p.State != "failed" && p.State != "recovered") {
			return p, fmt.Errorf("event %d: invalid packet run or state", e.Seq)
		}
		return p, nil
	case "recovered":
		if e.Ref == "" {
			return watchPacket{}, fmt.Errorf("event %d: recovered run is empty", e.Seq)
		}
	case "map":
		var m watchMap
		if err := json.Unmarshal([]byte(e.Line), &m); err != nil {
			return watchPacket{}, fmt.Errorf("event %d: map: %w", e.Seq, err)
		}
		if (m.Kind != "adf" && m.Kind != "observed") || m.Row == nil ||
			(m.Kind == "adf" && m.Row.str("node") != e.Ref) ||
			(m.Kind == "observed" && m.Row.str("from") != e.Ref) {
			return watchPacket{}, fmt.Errorf("event %d: invalid map row", e.Seq)
		}
		if m.Kind == "observed" {
			if m.Row.str("kind") != "node" && m.Row.str("to") == "" {
				return watchPacket{}, fmt.Errorf("event %d: map edge is missing its target", e.Seq)
			}
			if meta := m.Row.str("meta"); meta != "" && !json.Valid([]byte(meta)) {
				return watchPacket{}, fmt.Errorf("event %d: map node metadata is invalid", e.Seq)
			}
		}
	case "run":
		if strings.HasPrefix(e.Line, "{") {
			var run Run
			if err := json.Unmarshal([]byte(e.Line), &run); err != nil ||
				run.ID != e.Ref || run.Node == "" || run.Start.IsZero() ||
				(!run.End.IsZero() && run.End.Before(run.Start)) {
				return watchPacket{}, fmt.Errorf("event %d: invalid run record", e.Seq)
			}
			switch run.Status {
			case "Succeeded", "Failed", "Cancelled", "Running":
			default:
				return watchPacket{}, fmt.Errorf("event %d: invalid run status", e.Seq)
			}
		}
	case "update":
		var update Event
		if err := json.Unmarshal([]byte(e.Line), &update); err != nil ||
			update.DS != e.Ref || update.DS == "" || update.T.IsZero() ||
			update.Seen.IsZero() || update.Period == "" || update.How == "" ||
			update.T.After(update.Seen) || update.Rows < 0 || update.N < 0 {
			return watchPacket{}, fmt.Errorf("event %d: invalid dataset update", e.Seq)
		}
		switch update.kind() {
		case EvUpdate, EvRestate, EvFail, EvSkip:
		default:
			return watchPacket{}, fmt.Errorf("event %d: invalid dataset update kind", e.Seq)
		}
		switch update.Prec {
		case "s", "m", "d":
		default:
			return watchPacket{}, fmt.Errorf("event %d: invalid dataset precision", e.Seq)
		}
	case "refresh", "late", "failure", "error":
	case "heartbeat":
		if e.Ref != "" || e.Line != "" {
			return watchPacket{}, fmt.Errorf("event %d: heartbeat must not carry a payload", e.Seq)
		}
	default:
		return watchPacket{}, fmt.Errorf("event %d: unknown kind %q", e.Seq, e.Kind)
	}
	return watchPacket{}, nil
}

func packetDataset(out string) string {
	for _, field := range strings.Fields(out) {
		if strings.HasPrefix(field, "sql:") || strings.HasPrefix(field, "blob:") ||
			strings.HasPrefix(field, "delta:") {
			return field
		}
	}
	return ""
}

func (a *API) ingestEvents(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source string       `json:"source"`
		Events []WatchEvent `json:"events"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	receipt, err := a.IngestBatch(body.Source, body.Events)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrInvalidEventBatch) {
			code = http.StatusBadRequest
		}
		fail(w, code, "%v", err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

// IngestBatch is shared by the token-guarded API and verified disk transfers.
// Each accepted sequence is durable before it can be acknowledged to a sender.
func (a *API) IngestBatch(source string, events []WatchEvent) (EventReceipt, error) {
	if !radarSource.MatchString(source) || len(events) == 0 || len(events) > 100 {
		return EventReceipt{}, fmt.Errorf("%w: source must be a stable short id and events must contain 1..100 records", ErrInvalidEventBatch)
	}
	packets := make([]watchPacket, len(events))
	maps := make([]watchMap, len(events))
	runs := make([]Run, len(events))
	updates := make([]Event, len(events))
	var previous int64
	for i, e := range events {
		if e.Seq <= previous {
			return EventReceipt{}, fmt.Errorf("%w: event sequence must increase within the batch", ErrInvalidEventBatch)
		}
		p, err := validWatchEvent(e)
		if err != nil {
			return EventReceipt{}, fmt.Errorf("%w: %v", ErrInvalidEventBatch, err)
		}
		packets[i], previous = p, e.Seq
		if e.Kind == "map" {
			if err := json.Unmarshal([]byte(e.Line), &maps[i]); err != nil {
				return EventReceipt{}, fmt.Errorf("%w: event %d: %v", ErrInvalidEventBatch, e.Seq, err)
			}
		}
		if e.Kind == "run" && strings.HasPrefix(e.Line, "{") {
			if err := json.Unmarshal([]byte(e.Line), &runs[i]); err != nil {
				return EventReceipt{}, fmt.Errorf("%w: event %d: %v", ErrInvalidEventBatch, e.Seq, err)
			}
		}
		if e.Kind == "update" {
			if err := json.Unmarshal([]byte(e.Line), &updates[i]); err != nil {
				return EventReceipt{}, fmt.Errorf("%w: event %d: %v", ErrInvalidEventBatch, e.Seq, err)
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	accepted, ignored := 0, 0
	for i, e := range events {
		if e.Seq <= a.ingest.cursors[source] {
			continue
		}
		if _, err := a.store.Append("radar-events", e.At, struct {
			Source string `json:"source"`
			WatchEvent
		}{source, e}); err != nil {
			return EventReceipt{}, fmt.Errorf("saving event %d: %w", e.Seq, err)
		}
		state := ""
		run := ""
		var notification watchNotification
		var err error
		switch e.Kind {
		case "packet":
			p := packets[i]
			run, state = p.Run, p.State
			notification, err = a.applyWatchPacket(p, e.At)
			if err != nil {
				return EventReceipt{}, fmt.Errorf("applying packet %d: %w", e.Seq, err)
			}
		case "recovered":
			run, state = e.Ref, "recovered"
			if err := a.recoverRun(run, e.At); err != nil {
				return EventReceipt{}, fmt.Errorf("recovering run %d: %w", e.Seq, err)
			}
		case "map":
			if err := a.applyWatchMap(maps[i], e.At); err != nil {
				return EventReceipt{}, fmt.Errorf("applying map event %d: %w", e.Seq, err)
			}
		case "run":
			if runs[i].ID == "" {
				ignored++ // older compact helper events
			} else if _, err := a.store.Append("runs", e.At, runs[i]); err != nil {
				return EventReceipt{}, fmt.Errorf("saving run event %d: %w", e.Seq, err)
			}
		case "update":
			if _, err := a.store.Append("updates", e.At, updates[i]); err != nil {
				return EventReceipt{}, fmt.Errorf("saving dataset update %d: %w", e.Seq, err)
			}
		default:
			ignored++ // preserved in radar-events for later consumers
		}

		cursor := ingestCursor{Source: source, Seq: e.Seq, Run: run, State: state}
		if e.Kind == "heartbeat" {
			cursor.Heartbeat = e.At
		}
		if _, err := a.store.Append("radar-ingest", e.At, cursor); err != nil {
			return EventReceipt{}, fmt.Errorf("acknowledging event %d: %w", e.Seq, err)
		}
		a.ingest.cursors[source] = e.Seq
		if cursor.Heartbeat.After(a.ingest.heartbeats[source]) {
			a.ingest.heartbeats[source] = cursor.Heartbeat
		}
		if run != "" {
			a.ingest.runs[run] = state
		}
		if !e.At.Before(time.Now().Add(-15 * time.Minute)) {
			a.pushAlerts(notification.alerts, notification.commits, notification.previous, time.Now())
		}
		accepted++
	}
	return EventReceipt{Upto: a.ingest.cursors[source], Accepted: accepted, Ignored: ignored}, nil
}

func (a *API) applyWatchMap(m watchMap, at time.Time) error {
	sess, err := a.session()
	if err != nil {
		return err
	}
	var used int
	if m.Kind == "adf" {
		used = IngestADF(sess.Graph, []MapRow{m.Row}, at)
	} else {
		used = IngestObserved(sess.Graph, []MapRow{m.Row}, at)
	}
	if used != 1 {
		return fmt.Errorf("map row has no usable node or edge")
	}
	return SaveGraph(a.store, sess.Graph, at)
}

type watchNotification struct {
	alerts   []Alert
	commits  []Commit
	previous []Alert
}

func (a *API) applyWatchPacket(p watchPacket, at time.Time) (watchNotification, error) {
	var cf CommitFile
	if err := LoadConfig(filepath.Join(a.store.Dir(), "config", "commitments.json"), &cf); err != nil {
		return watchNotification{}, err
	}
	sess, err := a.session()
	if err != nil {
		return watchNotification{}, err
	}
	current, err := LoadIncidents(a.store)
	if err != nil {
		return watchNotification{}, err
	}
	previous, err := LoadAlerts(a.store)
	if err != nil {
		return watchNotification{}, err
	}
	tg, err := LoadTriage(a.store, current, cf.Commitments, sess.Graph)
	if err != nil {
		return watchNotification{}, err
	}
	tg.Calendar = sess.Holidays
	root := ""
	if len(p.Chain) > 0 {
		root = p.Chain[len(p.Chain)-1]
	}
	inc, alerts := tg.Apply(TriagePacket{Run: p.Run, Pipeline: p.Pipeline, At: at, Recovered: p.State == "recovered",
		Category: p.Category, Sig: p.Sig, Root: root, Dataset: packetDataset(p.Out), Message: p.Message}, at, time.UTC)
	if p.State == "recovered" && a.allRecovered(inc.Members, p.Run) {
		inc.State = IncRecovered
	}
	if _, err := SaveIncident(a.store, at, inc); err != nil {
		return watchNotification{}, err
	}
	a.inc.Put(inc)
	if err := tg.SaveAlerts(a.store, at, alerts); err != nil {
		return watchNotification{}, err
	}
	return watchNotification{alerts: alerts, commits: cf.Commitments, previous: previous}, nil
}

func (a *API) allRecovered(members []string, current string) bool {
	for _, run := range members {
		if run != current && a.ingest.runs[run] != "recovered" {
			return false
		}
	}
	return true
}

func (a *API) recoverRun(run string, at time.Time) error {
	for _, inc := range a.inc.List("") {
		if !contains(inc.Members, run) || !a.allRecovered(inc.Members, run) {
			continue
		}
		if inc.State != IncOpen && inc.State != IncAcked {
			continue
		}
		inc.State = IncRecovered
		inc.Last = at
		if _, err := SaveIncident(a.store, at, inc); err != nil {
			return err
		}
		a.inc.Put(inc)
	}
	return nil
}
