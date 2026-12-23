// Package rdpbridge is milestone 1 of the Windows App RDP bridge (see
// docs/WINDOWS_APP_PLAN.md): the carrier-agnostic link that every transport sits
// under.
//
// The session boundary is treated as a two-clock datalink, not a network. Raw
// bytes cross it over some Transport (an in-memory loopback here; later a
// clipboard, a Teams relay, a reverse tunnel, or the optical GVC + typed
// console). On top of any Transport, Link provides reliable, ordered,
// deduplicated delivery of messages using sequence numbers, a CRC per frame,
// cumulative acknowledgements and retransmission. GBP is the compact binary
// message layer (opcodes + varints + preset-dictionary DEFLATE, see codec.go)
// carried as a Link payload; an optional AES-GCM Sealer encrypts each payload
// with the frame seq as nonce input, so only the auth tag rides the wire.
//
// Nothing in this package is Windows-specific, so the whole stack - framing,
// ack/retransmit and the GBP envelope - is exercised by LoopbackTransport with
// injectable loss, duplication, corruption and reordering, with no screen, no
// RDP and no Teams. That loopback harness is the deterministic ground truth the
// later carriers are tested against for parity.
package rdpbridge
