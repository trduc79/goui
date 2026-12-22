package disktalk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"goui/internal/filelock"
)

// The request queue (Phase D4): the host seals requests into in\r<seq>.gdk and
// keeps a fixed-name head q.gdk saying how far the queue goes. The helper reads
// the head, then the requests in sequence, and runs each through the same
// executor a screen request uses. No listing is needed.
//
// Replay protection: the helper keeps the last sequence number in
// disk\queue.json, written BEFORE a request runs (a crash does not run it
// twice). The head has a Base: when the head is lost and made again its Base is
// the host's clock, above every old request, so restoring an old head cannot
// replay anything. If the helper's own state is lost, the current generation
// runs again (at-least-once); that is a local mishap, not something the host
// can cause, and it is audited.

// QueueHead is the payload of q.gdk.
type QueueHead struct {
	V     int    `json:"v"`
	Base  uint64 `json:"base"` // where this generation started
	Head  uint64 `json:"head"` // the newest request
	Epoch string `json:"epoch"` // for the audit
}

// QueuedRequest is the payload of r<seq>.gdk: the same op and argument a screen
// request carries, plus an id that its answer must repeat (a sequence number
// can come round again after a head is restored, an id cannot).
type QueuedRequest struct {
	V     int    `json:"v"`
	Seq   uint64 `json:"seq"`
	RID   string `json:"rid"`
	Epoch string `json:"epoch"`
	Op    uint8  `json:"op"`
	Arg   string `json:"arg"`
	Reply bool   `json:"reply,omitempty"` // the host is waiting for an answer
}

// queueState is where the helper's queue got to. It survives a restart.
type queueState struct {
	V     int    `json:"v"`
	Last  uint64 `json:"last"`
	Epoch string `json:"epoch"`
}

// QueueMax is the largest request file (a ps script or SQL text can be big).
const QueueMax = 4 << 20

// Enqueue writes one sealed request and moves the head; it returns the request's
// sequence number and id (which the answer repeats). wantReply asks the helper
// for an answer. It runs on the host, where the share is a local folder (the
// collector writes there the same way). A lock makes two host processes write in
// turn.
func Enqueue(dir, ns string, keys Keys, op uint8, arg string, wantReply bool) (uint64, string, error) {
	if ns == "" {
		return 0, "", errors.New("disktalk: the namespace is needed")
	}
	if len(arg) > QueueMax {
		return 0, "", errors.New("disktalk: the request is too large")
	}
	in := join(dir, ns, "in")
	if err := os.MkdirAll(in, 0o700); err != nil {
		return 0, "", err
	}
	lock, err := filelock.Acquire(join(in, "q.lock"), 10*time.Second)
	if err != nil {
		return 0, "", err
	}
	defer lock.Release()
	cleanOldResponses(dir, ns)
	key := keys.Queue(ns)
	head := readHead(in, key)
	if head.V != 1 {
		// A new generation: its base is the clock, above anything an old head
		// or an old request file could hold.
		base := uint64(time.Now().Unix())
		if base < 2 {
			base = 2
		}
		var r [4]byte
		if _, err := rand.Read(r[:]); err != nil {
			return 0, "", err
		}
		head = QueueHead{V: 1, Base: base, Head: base - 1, Epoch: hex.EncodeToString(r[:])}
	}
	seq := head.Head + 1
	if seq > 1<<32-1 {
		return 0, "", errors.New("disktalk: the request queue is full")
	}
	var ridb [8]byte
	if _, err := rand.Read(ridb[:]); err != nil {
		return 0, "", err
	}
	rid := hex.EncodeToString(ridb[:])
	body, _ := json.Marshal(QueuedRequest{V: 1, Seq: seq, RID: rid, Epoch: head.Epoch, Op: op, Arg: arg, Reply: wantReply})
	var xid [8]byte
	if _, err := rand.Read(xid[:]); err != nil {
		return 0, "", err
	}
	file, err := Seal(key, Header{Kind: KindRequest, XID: xid, Index: uint32(seq), Attempt: 1}, body)
	if err != nil {
		return 0, "", err
	}
	// Written under a temp name and renamed: the helper never sees half a request.
	tmp := join(in, RequestName(seq)+".tmp")
	if err := os.WriteFile(tmp, file, 0o600); err != nil {
		return 0, "", err
	}
	if err := os.Rename(tmp, join(in, RequestName(seq))); err != nil {
		return 0, "", err
	}
	head.Head = seq
	hb, _ := json.Marshal(head)
	var qx [8]byte
	if _, err := rand.Read(qx[:]); err != nil {
		return 0, "", err
	}
	hf, err := Seal(key, Header{Kind: KindRequest, XID: qx, Index: 0, Attempt: 2}, hb)
	if err != nil {
		return 0, "", err
	}
	qtmp := join(in, QueueHeadName+".tmp")
	if err := os.WriteFile(qtmp, hf, 0o600); err != nil {
		return 0, "", err
	}
	if err := os.Rename(qtmp, join(in, QueueHeadName)); err != nil {
		return 0, "", err
	}
	cleanOldRequests(in)
	return seq, rid, nil
}

// readHead opens q.gdk; the zero value when it is missing or not a head.
func readHead(in string, key []byte) QueueHead {
	b, err := os.ReadFile(join(in, QueueHeadName))
	if err != nil {
		return QueueHead{}
	}
	hdr, pt, err := Open(key, b)
	if err != nil || hdr.Kind != KindRequest || hdr.Index != 0 || hdr.Attempt != 2 {
		return QueueHead{}
	}
	var head QueueHead
	if json.Unmarshal(pt, &head) != nil || head.V != 1 || head.Head < head.Base {
		return QueueHead{}
	}
	return head
}

// cleanOldRequests deletes request files older than a week. The host side of
// the share is a local folder, so it may list and delete there.
func cleanOldRequests(in string) {
	ents, _ := os.ReadDir(in)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "r") || !strings.HasSuffix(e.Name(), ".gdk") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			_ = os.Remove(join(in, e.Name()))
		}
	}
}

// queuePath is the helper's record of the last request it ran.
func (h *Helper) queuePath() string { return join(h.cfg.StateDir, "disk", "queue.json") }

// loadQueue reads the last sequence number (a missing file is a fresh queue).
func (h *Helper) loadQueue() {
	b, err := os.ReadFile(h.queuePath())
	if err != nil {
		h.queueLost = true
		return
	}
	var q queueState
	if json.Unmarshal(b, &q) != nil || q.V != 1 {
		h.queueLost = true
		return
	}
	h.queueLast, h.queueEpoch = q.Last, q.Epoch
}

// saveQueueLocked writes the queue state and reports whether it worked; the
// caller holds h.mu. A request is not run when its position cannot be saved.
func (h *Helper) saveQueueLocked() error {
	b, _ := json.Marshal(queueState{V: 1, Last: h.queueLast, Epoch: h.queueEpoch})
	tmp := h.queuePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, h.queuePath())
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

// pollQueue runs every request the head announces and the helper has not run.
func (h *Helper) pollQueue() {
	if h.cfg.QueueExec == nil {
		return
	}
	key := h.cfg.Keys.Queue(h.cfg.Namespace)
	hb, err := h.drive.ReadSmall(join(h.inDir, QueueHeadName), QueueMax)
	if err != nil {
		return // nothing queued
	}
	hdr, pt, err := Open(key, hb)
	if err != nil || hdr.Kind != KindRequest || hdr.Index != 0 || hdr.Attempt != 2 {
		return
	}
	var head QueueHead
	if json.Unmarshal(pt, &head) != nil || head.V != 1 || head.Head < head.Base {
		return
	}
	h.mu.Lock()
	if h.queueLost {
		// The state file is gone (a local mishap): run this generation again,
		// from its base, and say so. A crash mid-request is not this case: the
		// position is saved before a request runs.
		h.cfg.Audit("disk.request", map[string]any{"err": "the queue position was lost; this generation may run again", "seq": head.Base})
		h.queueLost = false
	}
	if h.queueLast+1 < head.Base {
		// A new generation (its head was lost and made again): its base is
		// above every old request, so old files cannot run.
		h.queueLast = head.Base - 1
		h.cfg.Audit("disk.request", map[string]any{"err": "a new queue generation; started at its base", "seq": h.queueLast})
	}
	_ = h.saveQueueLocked()
	h.mu.Unlock()

	for {
		h.mu.Lock()
		seq := h.queueLast + 1
		h.mu.Unlock()
		if seq > head.Head {
			return
		}
		rb, err := h.drive.ReadSmall(join(h.inDir, RequestName(seq)), QueueMax)
		if err != nil {
			return // not written yet (the head is only moved after it is)
		}
		hdr, rp, err := Open(key, rb)
		var req QueuedRequest
		good := err == nil && hdr.Kind == KindRequest && uint64(hdr.Index) == seq &&
			json.Unmarshal(rp, &req) == nil && req.V == 1 && req.Seq == seq
		if !good {
			h.mu.Lock()
			if h.badSeq != seq {
				h.badSeq, h.badCount = seq, 0
			}
			h.badCount++
			n := h.badCount
			h.mu.Unlock()
			if n < 5 {
				return // maybe still arriving: try again
			}
			h.cfg.Audit("disk.request", map[string]any{"seq": seq, "err": "unreadable; skipped"})
		} else {
			// The position is saved before it runs: a crash must not run it twice.
			h.mu.Lock()
			h.queueLast, h.queueEpoch = seq, head.Epoch
			saveErr := h.saveQueueLocked()
			h.mu.Unlock()
			if saveErr != nil {
				h.cfg.Audit("disk.request", map[string]any{"seq": seq, "err": "the queue position could not be saved; not run"})
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
			go func() {
				select {
				case <-h.stop:
					cancel()
				case <-ctx.Done():
				}
			}()
			out, rerr := h.cfg.QueueExec(ctx, req.Op, req.Arg)
			cancel()
			fields := map[string]any{"seq": seq, "op": req.Op, "epoch": req.Epoch}
			if rerr != nil {
				fields["err"] = shortErr(rerr)
			}
			h.cfg.Audit("disk.request", fields)
			h.reply(req, out, rerr)
			continue
		}
		// A skipped request: move past it (nothing to answer: it could not be read).
		h.mu.Lock()
		h.queueLast, h.queueEpoch = seq, head.Epoch
		_ = h.saveQueueLocked()
		h.mu.Unlock()
	}
}

// reply writes the small answer of a request as a sealed file the host can
// read: out\res\r<seq>-res.gdk. It repeats the request's seq and id, so a stale
// answer (a sequence number comes round again after a head is restored) is
// never taken for this one. The collector ignores the res\ folder. A failure to
// write it is not fatal, but the host should not wait for nothing.
func (h *Helper) reply(req QueuedRequest, data []byte, rerr error) {
	if !req.Reply {
		return
	}
	dir := join(h.outDir, ResponseDir)
	fail := func(err error) {
		h.cfg.Audit("disk.reply", map[string]any{"seq": req.Seq, "err": shortErr(err)})
	}
	if err := h.drive.MkdirAll(dir); err != nil {
		fail(err)
		return
	}
	body := map[string]any{"v": 1, "seq": req.Seq, "rid": req.RID, "ok": rerr == nil}
	if rerr != nil {
		body["err"] = shortErr(rerr)
	} else {
		body["data"] = data // []byte: base64 in JSON, so any bytes survive
	}
	p, _ := json.Marshal(body)
	var xid [8]byte
	if _, err := rand.Read(xid[:]); err != nil {
		fail(err)
		return
	}
	file, err := Seal(h.cfg.Keys.Queue(h.cfg.Namespace), Header{Kind: KindRequest, XID: xid, Index: uint32(req.Seq), Attempt: 3}, p)
	if err != nil {
		fail(err)
		return
	}
	if _, err := h.drive.WriteFileOn(slotCtrl, join(dir, ResponseName(req.Seq)), file); err != nil {
		fail(err)
	}
}

// cleanOldResponses deletes answer files older than a week (the host side may
// list and delete on the share; the helper may not).
func cleanOldResponses(dir, ns string) {
	folder := join(dir, ns, "out", ResponseDir)
	ents, _ := os.ReadDir(folder)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
			_ = os.Remove(join(folder, e.Name()))
		}
	}
}

// QueueState is the helper's queue position (for status and tests).
func (h *Helper) QueueState() (last uint64, epoch string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.queueLast, h.queueEpoch
}
