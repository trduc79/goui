package visualcode

import (
	"bytes"
	"testing"
)

func TestGFArithmetic(t *testing.T) {
	// The 0x11D field: α^0=1, α^1=2, α^8=0x1D.
	if rsExp[0] != 1 || rsExp[1] != 2 || rsExp[8] != 0x1D {
		t.Fatalf("exp table: %d %d %d", rsExp[0], rsExp[1], rsExp[8])
	}
	for a := 1; a < 256; a++ {
		if gfMul(byte(a), 1) != byte(a) {
			t.Fatalf("a*1 != a for %d", a)
		}
		if gfMul(byte(a), gfDiv(1, byte(a))) != 1 {
			t.Fatalf("a * a^-1 != 1 for %d", a)
		}
		for _, b := range []int{2, 29, 100, 255} {
			if gfMul(byte(a), byte(b)) != gfMul(byte(b), byte(a)) {
				t.Fatalf("mul not commutative for %d, %d", a, b)
			}
			if gfMul(byte(b), gfDiv(byte(a), byte(b))) != byte(a) {
				t.Fatalf("(a/b)*b != a for %d, %d", a, b)
			}
		}
	}
}

func TestRSEncodeDecode(t *testing.T) {
	data := make([]byte, 64)
	for i := range data {
		data[i] = byte(i*7 + 3)
	}
	const parity = 16
	code := rsEncode(data, parity)
	if len(code) != len(data)+parity {
		t.Fatalf("len = %d", len(code))
	}
	if got, err := rsDecode(code, parity); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("clean: %v", err)
	}
	// Up to parity/2 byte errors anywhere are corrected.
	for _, nerr := range []int{1, 4, parity / 2} {
		damaged := append([]byte(nil), code...)
		for i := 0; i < nerr; i++ {
			pos := (i*13 + 5) % len(damaged)
			damaged[pos] ^= byte(0x5A + i)
			if damaged[pos] == code[pos] {
				damaged[pos] ^= 0xFF
			}
		}
		got, err := rsDecode(damaged, parity)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%d errors: %v", nerr, err)
		}
	}
	// A single fully missing symbol is recovered too.
	damaged := append([]byte(nil), code...)
	damaged[9] = 0
	if got, err := rsDecode(damaged, parity); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("missing symbol: %v", err)
	}
	// Beyond the correction limit it must not return the original silently.
	damaged = append([]byte(nil), code...)
	for i := 0; i < parity; i++ {
		damaged[i] ^= 0xFF
	}
	if got, err := rsDecode(damaged, parity); err == nil && bytes.Equal(got, data) {
		t.Fatal("16 corruptions in an 8-error-correcting code decoded to the original")
	}
}
