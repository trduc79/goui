package disktalk

import (
	"bytes"
	"testing"
)

func testKeys() Keys { return NewKeys([]byte("0123456789abcdef0123456789abcdef")) }

func TestSealOpenRoundTripEveryKind(t *testing.T) {
	k := testKeys()
	xid := [8]byte{1, 2, 3, 4, 5, 6, 7, 8}
	for _, kind := range []byte{KindChunk, KindManifest, KindProbe, KindAck} {
		key := k.Transfer(xid)
		h := Header{Kind: kind, Flags: FlagGzip, XID: xid, Index: 7, Attempt: 2}
		pl := []byte("some payload \x00\x01\x02 of bytes")
		f, err := Seal(key, h, pl)
		if err != nil {
			t.Fatal(err)
		}
		if len(f) != headerLen+len(pl)+tagLen {
			t.Errorf("kind %d: size %d", kind, len(f))
		}
		got, back, err := Open(key, f)
		if err != nil || !bytes.Equal(back, pl) || got.Kind != kind || got.Index != 7 || got.Attempt != 2 || got.XID != xid {
			t.Errorf("kind %d: %+v %q %v", kind, got, back, err)
		}
	}
}

func TestOpenRejectsDamage(t *testing.T) {
	k := testKeys()
	xid := [8]byte{9}
	key := k.Transfer(xid)
	f, _ := Seal(key, Header{Kind: KindChunk, XID: xid, Index: 1}, []byte("hello hello hello"))
	// A flipped bit anywhere fails: header bytes (CRC or tag), payload, tag.
	for i := range f {
		g := append([]byte(nil), f...)
		g[i] ^= 0x01
		if _, _, err := Open(key, g); err == nil {
			t.Fatalf("a flip at byte %d was accepted", i)
		}
	}
	// A header the CRC passes but the tag does not: re-CRC a changed index.
	g := append([]byte(nil), f...)
	h, _ := ParseHeader(g)
	h.Index = 2
	copy(g, h.bytes())
	if _, _, err := Open(key, g); err != ErrBad {
		t.Errorf("changed index with a good CRC: %v", err)
	}
	// Wrong key, truncated, extended.
	if _, _, err := Open(k.Transfer([8]byte{10}), f); err != ErrBad {
		t.Errorf("wrong key: %v", err)
	}
	if _, _, err := Open(key, f[:len(f)-1]); err != ErrShort {
		t.Errorf("truncated: %v", err)
	}
	if _, _, err := Open(key, f[:20]); err != ErrShort {
		t.Errorf("torn header: %v", err)
	}
	if _, _, err := Open(key, append(append([]byte(nil), f...), 0)); err != ErrBad {
		t.Errorf("extended: %v", err)
	}
	// A different link key gives different keys.
	if bytes.Equal(NewKeys([]byte("other key other key other key 12")).Transfer(xid), key) {
		t.Error("two link keys gave one transfer key")
	}
}

func TestNoncesDoNotRepeat(t *testing.T) {
	seen := map[string]bool{}
	for _, kind := range []byte{KindChunk, KindManifest} {
		for idx := uint32(0); idx < 5; idx++ {
			for att := uint16(0); att < 5; att++ {
				n := string(nonce(Header{Kind: kind, Index: idx, Attempt: att}))
				if seen[n] {
					t.Fatalf("nonce repeated for %d/%d/%d", kind, idx, att)
				}
				seen[n] = true
			}
		}
	}
	if string(nonce(Header{Kind: KindAck})) == string(nonce(Header{Kind: KindChunk})) {
		t.Error("ack and chunk nonces equal")
	}
	// A queue file's nonce comes from its file id, so a rewritten head never
	// reuses one.
	a := nonce(Header{Kind: KindRequest, XID: [8]byte{1}})
	c := nonce(Header{Kind: KindRequest, XID: [8]byte{2}})
	if string(a) == string(c) {
		t.Error("two queue files share a nonce")
	}
}

func TestNames(t *testing.T) {
	x := [8]byte{0xab, 0xcd, 0xef, 1, 2, 3, 4, 5}
	p, ok := ParseName(ChunkName(x, 17, 3))
	if !ok || p.Kind != KindChunk || p.XID != x || p.Index != 17 || p.Attempt != 3 {
		t.Errorf("chunk: %+v %v", p, ok)
	}
	p, ok = ParseName(ManifestName(x, 2))
	if !ok || p.Kind != KindManifest || p.XID != x || p.Attempt != 2 {
		t.Errorf("manifest: %+v %v", p, ok)
	}
	p, ok = ParseName(ProbeName("0a1b2c3d"))
	if !ok || p.Kind != KindProbe || p.Rand != "0a1b2c3d" {
		t.Errorf("probe: %+v %v", p, ok)
	}
	for _, bad := range []string{"", "ack.gdk", "x.gdk", "xzzzzzzzzzzzzzzzz-000001-a1.gdk", "x" + XIDString(x) + "-1-a1.gdk", "x" + XIDString(x) + "-000001-a1.gdk.tmp", "p123.gdk", "pzzzzzzzz.gdk"} {
		if _, ok := ParseName(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	if testKeys().Namespace("host\\user") == testKeys().Namespace("host\\other") || len(testKeys().Namespace("a")) != 8 {
		t.Error("namespace")
	}
}
