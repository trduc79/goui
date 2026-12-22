package disktalk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// The request queue (Phase D4): the host seals requests into in\r<seq>.gdk and
// keeps a fixed-name head q.gdk saying how far the queue goes. The helper reads
// the head, then the requests in sequence, and runs each through the same
// executor a screen request uses. No listing is needed, and a request runs at
// most once: the last sequence number is kept in disk\queue.json.

// QueueHead is the payload of q.gdk.
type QueueHead struct {
	V     int    `json:"v"`
	Head  uint64 `json:"head"`
	Epoch string `json:"epoch"` // the host's queue epoch, for the audit
}

// QueuedRequest is the payload of r<seq>.gdk: the same op and argument a screen
// request carries.
type QueuedRequest struct {
	V     int    `json:"v"`
	Seq   uint64 `json:"seq"`
	Epoch string `json:"epoch"`
	Op    uint8  `json:"op"`
	Arg   string `json:"arg"`
}

// queueState is where the helper's queue got to. It survives a restart, so a
// request file left on the share can never run twice.
type queueState struct {
	V     int    `json:"v"`
	Last  uint64 `json:"last"`
	Epoch string `json:"epoch"`
}

// Enqueue writes one sealed request and moves the head. It runs on the host,
// where the share is a local folder (the collector writes there the same way).
func Enqueue(dir, ns string, keys Keys, op uint8, arg string) (uint64, error) {
	if ns == "" {
		return 0, errors.New("disktalk: the namespace is needed")
	}
	in := join(dir, ns, "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		return 0, err
	}
	key := keys.Queue(ns)
	var head QueueHead
	if b, err := os.ReadFile(join(in, QueueHeadName)); err == nil {
		if _, pt, err := Open(key, b); err == nil {
			_ = json.Unmarshal(pt, &head)
		}
	}
	if head.V != 1 {
		head = QueueHead{V: 1}
	}
	if head.Epoch == "" {
		var r [4]byte
		if _, err := rand.Read(r[:]); err != nil {
			return 0, err
		}
		head.Epoch = hex.EncodeToString(r[:])
	}
	seq := head.Head + 1
	if seq > 1<<32-1 {
		return 0, errors.New("disktalk: the request queue is full")
	}
	body, _ := json.Marshal(QueuedRequest{V: 1, Seq: seq, Epoch: head.Epoch, Op: op, Arg: arg})
	file, err := Seal(key, Header{Kind: KindRequest, Index: uint32(seq), Attempt: 1}, body)
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(join(in, RequestName(seq)), file, 0o600); err != nil {
		return 0, err
	}
	head.Head = seq
	hb, _ := json.Marshal(head)
	hf, err := Seal(key, Header{Kind: KindRequest, Index: 0, Attempt: 2}, hb)
	if err != nil {
		return 0, err
	}
	tmp := join(in, QueueHeadName+".tmp")
	if err := os.WriteFile(tmp, hf, 0o600); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, join(in, QueueHeadName)); err != nil {
		return 0, err
	}
	return seq, nil
}

// queuePath is the helper's record of the last request it ran.
func (h *Helper) queuePath() string { return join(h.cfg.StateDir, "disk", "queue.json") }

// loadQueue reads the last sequence number (a missing file is a fresh queue).
func (h *Helper) loadQueue() {
	b, err := os.ReadFile(h.queuePath())
	if err != nil {
		return
	}
	var q queueState
	if json.Unmarshal(b, &q) == nil && q.V == 1 {
		h.queueLast, h.queueEpoch = q.Last, q.Epoch
	}
}

// saveQueueLocked writes the queue state; the caller holds h.mu.
func (h *Helper) saveQueueLocked() {
	b, _ := json.Marshal(queueState{V: 1, Last: h.queueLast, Epoch: h.queueEpoch})
	tmp := h.queuePath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, h.queuePath())
	}
}

// queueLoop runs the queued requests until the helper stops.
func (h *Helper) queueLoop() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-t.C:
			h.pollQueue()
		}
	}
}

// pollQueue runs every request the head announces and the helper has not run
// yet. A request that cannot be read is retried a few rounds (a file may still
// be arriving) and then skipped, with an audit line, so it cannot block the
// queue for ever.
func (h *Helper) pollQueue() {
	if h.cfg.QueueExec == nil {
		return
	}
	key := h.cfg.Keys.Queue(h.cfg.Namespace)
	hb, err := h.drive.ReadSmall(join(h.inDir, QueueHeadName), 64<<10)
	if err != nil {
		return // nothing queued
	}
	hdr, pt, err := Open(key, hb)
	if err != nil || hdr.Kind != KindRequest {
		return
	}
	var head QueueHead
	if json.Unmarshal(pt, &head) != nil || head.V != 1 {
		return
	}
	for {
		h.mu.Lock()
		seq := h.queueLast + 1
		h.mu.Unlock()
		if seq > head.Head {
			return
		}
		rb, err := h.drive.ReadSmall(join(h.inDir, RequestName(seq)), 64<<10)
		if err != nil {
			return // not written yet: the next round gets it
		}
		hdr, rp, err := Open(key, rb)
		var req QueuedRequest
		good := err == nil && hdr.Kind == KindRequest && uint64(hdr.Index) == seq &&
			json.Unmarshal(rp, &req) == nil && req.V == 1 && req.Seq == seq
		if !good {
			h.badRequest++
			if h.badRequest < 5 {
				return // maybe a partial file: try again
			}
			h.cfg.Audit("disk.request", map[string]any{"seq": seq, "err": "unreadable; skipped"})
			h.badRequest = 0
		} else {
			h.badRequest = 0
			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			_, rerr := h.cfg.QueueExec(ctx, req.Op, req.Arg)
			cancel()
			fields := map[string]any{"seq": seq, "op": req.Op, "epoch": req.Epoch}
			if rerr != nil {
				fields["err"] = shortErr(rerr)
			}
			h.cfg.Audit("disk.request", fields)
		}
		h.mu.Lock()
		h.queueLast, h.queueEpoch = seq, head.Epoch
		h.saveQueueLocked()
		h.mu.Unlock()
	}
}

// QueueState is the helper's queue position (for status and tests).
func (h *Helper) QueueState() (last uint64, epoch string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.queueLast, h.queueEpoch
}
