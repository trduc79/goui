package main

import (
	"encoding/json"
	"strings"
	"sync"

	"goui/internal/rdpbridge"
	"goui/internal/shellreq"
)

// scriptsSent remembers which PowerShell scripts the helper was sent with "keep",
// so the next call sends the 16-character hash instead of the text (plan 6.6). The
// hub holds one for its life; if the helper restarted and forgot a script it says
// need-script and the call is sent again with the text.
type scriptsSent struct {
	mu sync.Mutex
	m  map[string]bool
}

// shorten rewrites a ps request. It returns the argument to send and the hash it
// relies on; inline says the text was sent (with keep) so the hash can be marked as
// known once the helper answered. Any other request is returned unchanged.
func (c *scriptsSent) shorten(op uint8, arg string) (send string, hash string, inline bool) {
	// Only the plain ps op: the hub retries a cached-script call after need-script,
	// which would replay an already-consumed stdin for a stream call.
	if op != rdpbridge.ExecPS {
		return arg, "", false
	}
	var req shellreq.PSReq
	if json.Unmarshal([]byte(arg), &req) != nil || len(req.Script) < shellreq.MinCacheScript || req.Hash != "" {
		return arg, "", false
	}
	h := shellreq.ScriptHash(req.Script)
	c.mu.Lock()
	known := c.m[h]
	c.mu.Unlock()
	if known {
		req.Script, req.Hash = "", h
	} else {
		req.Keep = true
	}
	out, err := marshalArg(req)
	if err != nil {
		return arg, "", false
	}
	return out, h, !known
}

// sent marks a script as held by the helper.
func (c *scriptsSent) sent(hash string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]bool{}
	}
	c.m[hash] = true
}

func (c *scriptsSent) forget(hash string) {
	c.mu.Lock()
	delete(c.m, hash)
	c.mu.Unlock()
}

// callScript sends a request through call, using the script cache for ps. call
// does the transport and returns the helper's reply; helperErr is true when the
// reply is a refusal from the helper (not a transport error), data holding its text.
func (c *scriptsSent) callScript(op uint8, arg string, call func(arg string) (data []byte, ok bool, err error)) ([]byte, bool, error) {
	send, hash, inline := c.shorten(op, arg)
	data, ok, err := call(send)
	if err != nil || hash == "" {
		return data, ok, err
	}
	if !ok && !inline && strings.HasPrefix(string(data), shellreq.NeedScript) {
		// The helper lost the script (restart, eviction): send the text again.
		c.forget(hash)
		var req shellreq.PSReq
		if json.Unmarshal([]byte(arg), &req) != nil {
			return data, ok, nil
		}
		req.Keep = true
		again, merr := marshalArg(req)
		if merr != nil {
			return data, ok, nil
		}
		data, ok, err = call(again)
		if err != nil {
			return data, ok, err
		}
	}
	if ok || !strings.HasPrefix(string(data), shellreq.NeedScript) {
		c.sent(hash) // the helper stores the script before it runs it
	}
	return data, ok, nil
}
