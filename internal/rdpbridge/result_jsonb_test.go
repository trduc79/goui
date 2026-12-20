package rdpbridge

import (
	"bytes"
	"testing"
)

func TestResultJSONRoundTrip(t *testing.T) {
	doc := []byte(`{"status":"ok","count":3,"items":[{"name":"a","role":"button"},{"name":"b","role":"button"}]}`)
	enc := Result{ID: 7, OK: true, Data: doc}.Encode()
	got, err := DecodeResult(enc)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 7 || !got.OK || !bytes.Equal(got.Data, doc) {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if len(enc) >= len(doc) {
		t.Fatalf("not smaller: %d >= %d", len(enc), len(doc))
	}
}

func TestResultNonJSONStaysRaw(t *testing.T) {
	for _, data := range [][]byte{[]byte("pong"), []byte("error: not found"), nil, []byte("{broken")} {
		for _, ok := range []bool{true, false} {
			got, err := DecodeResult(Result{ID: 1, OK: ok, Data: data}.Encode())
			if err != nil {
				t.Fatal(err)
			}
			if got.OK != ok || !bytes.Equal(got.Data, data) {
				t.Fatalf("mismatch for %q ok=%v: %+v", data, ok, got)
			}
		}
	}
}
