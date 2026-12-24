package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"goui/internal/disktalk"
	"goui/internal/radar"
	"goui/internal/shellx"
)

type radarDiskSender struct {
	helper   *disktalk.Helper
	watch    *shellx.RadarWatch
	inFlight *disktalk.Transfer
	upto     int64
}

func (s *radarDiskSender) Step() error {
	source := s.helper.Namespace()
	ack := s.helper.RadarAck(source)
	if s.inFlight != nil {
		if ack < s.upto {
			state := s.helper.StatusOf(s.inFlight)
			switch state.XS {
			case disktalk.XFailed, disktalk.XCancel, disktalk.XExpired:
				s.inFlight = nil
				return fmt.Errorf("radar disk transfer failed: %s", state.XS)
			default:
				return nil // the disk ACK does not mean the hub applied it
			}
		}
		s.inFlight = nil
	}
	events, err := s.watch.Pending(ack, 100)
	if err != nil || len(events) == 0 {
		return err
	}
	last := events[len(events)-1].Seq
	transfer, err := s.helper.Export(disktalk.Source{
		Family: "radar", Verb: source, Format: disktalk.FmtText, Class: 1, Redact: true,
		Name: fmt.Sprintf("radar-%s-%d-%d", source, events[0].Seq, last),
		Feed: func(_ func([]any) error, line func(string) error) error {
			for _, event := range events {
				b, err := json.Marshal(event)
				if err != nil {
					return err
				}
				if err := line(string(b)); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	s.inFlight, s.upto = transfer, last
	return nil
}

func radarDiskIngest(api *radar.API, source, path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	defer z.Close()
	const maxPlain = 256 << 10
	reader := bufio.NewScanner(io.LimitReader(z, maxPlain+1))
	reader.Buffer(make([]byte, 4096), 64<<10)
	var events []radar.WatchEvent
	for reader.Scan() {
		if len(events) >= 100 {
			return 0, fmt.Errorf("radar transfer exceeds 100 events")
		}
		var event radar.WatchEvent
		if err := json.Unmarshal(reader.Bytes(), &event); err != nil {
			return 0, fmt.Errorf("radar transfer event %d: %w", len(events), err)
		}
		events = append(events, event)
	}
	if err := reader.Err(); err != nil {
		return 0, err
	}
	if len(events) == 0 {
		return 0, fmt.Errorf("radar transfer is empty")
	}
	if n, err := z.Read(make([]byte, 1)); n > 0 || err == nil {
		return 0, fmt.Errorf("radar transfer exceeds %d bytes", maxPlain)
	} else if err != io.EOF {
		return 0, err
	}
	receipt, err := api.IngestBatch(source, events)
	if err != nil {
		return 0, err
	}
	if receipt.Upto < events[len(events)-1].Seq {
		return 0, fmt.Errorf("radar hub acknowledged %d before last event %d", receipt.Upto, events[len(events)-1].Seq)
	}
	return receipt.Upto, nil
}

func startRadarCollector(key []byte, dir, recv string, api *radar.API) (*disktalk.Collector, error) {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("-disk-dir %s is not a folder", dir)
	}
	if recv == "" {
		recv = filepath.Join(diskStateDir(), "recv")
	}
	c, err := disktalk.NewCollector(disktalk.CollectorConfig{
		Dir: dir, RecvDir: recv, Keys: disktalk.NewKeys(key),
		Audit: hostAudit, Metrics: diskMetrics,
		RadarIngest: func(source, path string) (int64, error) {
			return radarDiskIngest(api, source, path)
		},
	})
	if err != nil {
		return nil, err
	}
	c.Start(2 * time.Second)
	return c, nil
}
