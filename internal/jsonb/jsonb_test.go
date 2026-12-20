package jsonb

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func roundTrip(t *testing.T, in string) []byte {
	t.Helper()
	enc, err := Encode([]byte(in))
	if err != nil {
		t.Fatalf("encode %q: %v", in, err)
	}
	dec, err := Decode(enc)
	if err != nil {
		t.Fatalf("decode %q: %v", in, err)
	}
	if !sameDocument([]byte(in), dec) {
		t.Fatalf("not the same document:\n in  %s\n out %s", in, dec)
	}
	if bytes.ContainsAny(dec, " \n\t") && !strings.Contains(in, " ") && !strings.Contains(in, "\n") {
		// whitespace only appears inside strings
	}
	return enc
}

func TestRoundTripSamples(t *testing.T) {
	samples := []string{
		`null`, `true`, `false`, `0`, `31`, `32`, `-1`, `-32`, `9223372036854775807`, `9223372036854775808`, `-9223372036854775809`,
		`1.5`, `1e3`, `1E-9`, `-0`, `0.0`, `123456789012345678901234567890`,
		`""`, `"a"`, `"button"`, `"group chat"`, `"` + strings.Repeat("x", 63) + `"`, `"` + strings.Repeat("y", 64) + `"`,
		`"Zürich 日本語 \"quoted\" back\\slash \n tab\t <html> & more"`, `"\u00e9\u0000\u001f"`, `"😀 emoji"`,
		`[]`, `{}`, `[[]]`, `{"a":{}}`, `[1,2,3,[4,[5]]]`,
		`{"window_title":"Chat | x | Microsoft Teams","hwnd":9242716,"unread":false,"zzz_unknown_key":[1,"two",null]}`,
		`{"b":1,"a":2}`,          // key order must be kept
		`{"a":1,"a":2}`,          // duplicate keys kept as they are
		`{"x":1}` + "\n",         // trailing whitespace
		"  {\n  \"name\": \"x\",\n  \"h\": 5\n}\n", // indented input
	}
	for _, s := range samples {
		roundTrip(t, s)
	}
}

func TestEncodeRefusesWhatItCannotKeep(t *testing.T) {
	for _, s := range []string{"pong", "", "{", `{"a":1} {"b":2}`, `[1,2,]`, "\"bad \xff utf8\"", `"\ud800"`, `"\uD83D\uDE00"`} {
		if _, err := Encode([]byte(s)); err == nil {
			t.Errorf("%q should be refused", s)
		}
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		b := make([]byte, rng.Intn(40))
		rng.Read(b)
		_, _ = Decode(b) // must not panic or hang
	}
	if _, err := Decode(nil); err == nil {
		t.Error("empty input")
	}
	if _, err := Decode([]byte{tagNull, tagNull}); err == nil {
		t.Error("trailing bytes")
	}
}

func randValue(rng *rand.Rand, depth int) string {
	switch k := rng.Intn(9); {
	case depth > 4 || k < 3:
		switch rng.Intn(7) {
		case 0:
			return "null"
		case 1:
			return "true"
		case 2:
			return fmt.Sprint(rng.Intn(100) - 20)
		case 3:
			return fmt.Sprint(rng.Int63() - rng.Int63())
		case 4:
			return fmt.Sprintf("%g", rng.NormFloat64()*1e6)
		case 5:
			b, _ := json.Marshal(KeyTable[rng.Intn(len(KeyTable))])
			return string(b)
		default:
			words := []string{"", "x", "button", "naïve 日本", "a\"b", "line\nbreak", strings.Repeat("long", 30)}
			b, _ := json.Marshal(words[rng.Intn(len(words))])
			return string(b)
		}
	case k < 6:
		n := rng.Intn(6)
		if depth == 0 {
			n = rng.Intn(40)
		}
		parts := make([]string, n)
		for i := range parts {
			parts[i] = randValue(rng, depth+1)
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		n := rng.Intn(6)
		if depth == 0 {
			n = rng.Intn(40)
		}
		parts := make([]string, n)
		for i := range parts {
			key := fmt.Sprintf("k%d", rng.Intn(50))
			if rng.Intn(2) == 0 {
				key = KeyTable[rng.Intn(len(KeyTable))]
			}
			kb, _ := json.Marshal(key)
			parts[i] = string(kb) + ":" + randValue(rng, depth+1)
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
}

// Random documents of every shape come back exactly.
func TestRoundTripRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 3000; i++ {
		roundTrip(t, randValue(rng, 0))
	}
}

// A result shaped like a Teams snapshot is a fraction of its JSON size.
func TestSnapshotIsMuchSmaller(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"captured_at":"2026-12-20T17:00:00+07:00","hwnd":9242716,"title":"Chat | x | Microsoft Teams","exe":"ms-teams.exe","element_count":60,"truncated":false,"elements":[`)
	types := []string{"button", "group", "pane", "text", "image"}
	for i := 0; i < 60; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"type":%q,"name":"Item number %d","automation_id":"id-%d","class":"___77lcry0 f10pi13n","x":%d,"y":%d,"w":%d,"h":%d}`,
			types[i%5], i, i, 100+i*3, 50+i*20, 80, 52)
	}
	sb.WriteString(`]}`)
	in := sb.String()
	enc := roundTrip(t, in)
	t.Logf("snapshot: %d bytes of JSON -> %d bytes", len(in), len(enc))
	if len(enc)*100 > len(in)*55 {
		t.Errorf("expected well under the JSON size, got %d of %d", len(enc), len(in))
	}
	var zj, zb bytes.Buffer
	fw, _ := flate.NewWriter(&zj, flate.BestCompression)
	fw.Write([]byte(in))
	fw.Close()
	fw, _ = flate.NewWriter(&zb, flate.BestCompression)
	fw.Write(enc)
	fw.Close()
	t.Logf("after deflate: JSON %d bytes, binary %d bytes", zj.Len(), zb.Len())
	// the indented form (as `goui teams` prints it) shrinks even more
	var v any
	_ = json.Unmarshal([]byte(in), &v)
	ind, _ := json.MarshalIndent(v, "", "  ")
	encInd, err := Encode(ind)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("indented: %d bytes -> %d bytes", len(ind), len(encInd))
}

// A duplicate table entry would waste a code and make the order matter; both
// tables are append only, so catch a repeat when it is added.
func TestTablesHaveNoDuplicates(t *testing.T) {
	for name, tab := range map[string][]string{"KeyTable": KeyTable, "ValueTable": ValueTable} {
		seen := map[string]int{}
		for i, s := range tab {
			if j, dup := seen[s]; dup {
				t.Errorf("%s: %q at %d and %d", name, s, j, i)
			}
			seen[s] = i
		}
	}
}

// A shell reply (columns and rows) must survive the binary form exactly and be
// well under its JSON size.
func TestShellReplyRoundTrip(t *testing.T) {
	in := []byte(`{"cols":["pipeline","status","start","s","run"],"rows":[["ingest_daily","Failed","12-19T03:12:44",184,"#a1b2c3d4"],["load_dwh","Succeeded","12-19T04:00:01",1290,"#b2c3d4e5"]],"n":2,"ms":2140}`)
	enc, err := Encode(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Decode(enc)
	if err != nil || string(out) != string(in) {
		t.Fatalf("round trip: %s, %v", out, err)
	}
	if len(enc) >= len(in) {
		t.Errorf("encoded %d bytes, JSON is %d", len(enc), len(in))
	}
	t.Logf("%d -> %d bytes", len(in), len(enc))
}
