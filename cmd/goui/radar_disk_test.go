package main

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"goui/internal/disktalk"
	"goui/internal/radar"
	"goui/internal/shellx"
	helperradar "goui/internal/shellx/radar"
)

func TestRadarDiskIngestAcknowledgesOnlyValidEvents(t *testing.T) {
	api, err := radar.NewAPI(t.TempDir(), "test-token")
	if err != nil {
		t.Fatal(err)
	}

	defer api.Close()
	path := filepath.Join(t.TempDir(), "events.gz")
	write := func(lines ...string) {
		t.Helper()
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		z := gzip.NewWriter(f)
		for _, line := range lines {
			if _, err := z.Write([]byte(line + "\n")); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	event := radar.WatchEvent{Seq: 7, At: time.Now(), Kind: "run", Ref: "run-1", Line: "complete"}
	b, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	write(string(b), "not json")
	if _, err := radarDiskIngest(api, "source-1", path); err == nil {
		t.Fatal("invalid transfer was accepted")
	}
	write(string(b))
	if upto, err := radarDiskIngest(api, "source-1", path); err != nil || upto != 7 {
		t.Fatalf("ingest = %d, %v", upto, err)
	}
	if upto, err := radarDiskIngest(api, "source-1", path); err != nil || upto != 7 {
		t.Fatalf("retry = %d, %v", upto, err)
	}
	if _, err := radarDiskIngest(api, "../wrong-source", path); err == nil {
		t.Fatal("untrusted source was accepted")
	}
}

func TestRadarWatchEventsReachHubOverSealedDisk(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "radar.json")
	eventsPath := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(config, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sink, err := helperradar.NewFileSink(eventsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Write(helperradar.Event{Seq: 1, At: time.Now().Add(-time.Hour), Kind: "run", Ref: "run-1", Line: "complete"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err := shellx.New(shellx.Config{Families: []string{"az"}, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := shellx.StartRadarWatch(svc, config, eventsPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	key := []byte("0123456789abcdef0123456789abcdef")
	keys := disktalk.NewKeys(key)
	source := keys.Namespace("host\\user")
	share := t.TempDir()
	helper, err := disktalk.NewHelper(disktalk.Config{Remote: share, StateDir: t.TempDir(),
		Keys: keys, Namespace: source, HostMinFree: -1, LocalMin: -1, AckEvery: 20 * time.Millisecond,
		Free: func(string) (int64, error) { return 1 << 40, nil }})
	if err != nil {
		t.Fatal(err)
	}
	helper.Start()
	defer helper.Close()
	api, err := radar.NewAPI(t.TempDir(), "test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	collector, err := disktalk.NewCollector(disktalk.CollectorConfig{Dir: share, RecvDir: t.TempDir(),
		Keys: keys, MinFree: -1, AckEvery: 20 * time.Millisecond,
		Free: func(string) (int64, error) { return 1 << 40, nil },
		RadarIngest: func(source, path string) (int64, error) {
			return radarDiskIngest(api, source, path)
		}})
	if err != nil {
		t.Fatal(err)
	}
	collector.Start(20 * time.Millisecond)
	defer collector.Close()
	sender := &radarDiskSender{helper: helper, watch: watch}
	if err := sender.Step(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for helper.RadarAck(source) < 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := helper.RadarAck(source); got != 1 {
		t.Fatalf("hub did not acknowledge sealed event, upto %d", got)
	}
	if err := sender.Step(); err != nil {
		t.Fatal(err)
	}
	_, transfers := helper.StatusAll()
	if len(transfers) != 1 {
		t.Fatalf("acknowledged event was resent: %d transfers", len(transfers))
	}
}
