package visualcode

// Reed-Solomon over GF(256) with the QR-code field polynomial 0x11D. Used by
// GVC-1 to *correct* a damaged code: with `parity` check symbols, up to
// parity/2 byte errors anywhere in a frame are recovered, like a QR code.
//
// Polynomials here are simple byte slices in ascending degree order for the
// decoder internals (poly[0] is the constant term), except the codeword itself,
// which is transmitted highest degree first (the first byte is the first
// module).

import "errors"

// ErrTooManyErrors means the damage exceeds the configured parity.
var ErrTooManyErrors = errors.New("visualcode: too many errors to correct")

var (
	rsExp [512]byte
	rsLog [256]int
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		rsExp[i] = byte(x)
		rsLog[x] = i
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < len(rsExp); i++ {
		rsExp[i] = rsExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return rsExp[rsLog[a]+rsLog[b]]
}

func gfDiv(a, b byte) byte {
	if a == 0 {
		return 0
	}
	if b == 0 {
		panic("visualcode: division by zero in GF(256)")
	}
	return rsExp[(rsLog[a]-rsLog[b]+255)%255]
}

// genPoly is the generator polynomial with roots α^0..α^(parity-1), highest
// degree first.
func genPoly(parity int) []byte {
	g := []byte{1}
	for i := 0; i < parity; i++ {
		next := make([]byte, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, rsExp[i])
		}
		g = next
	}
	return g
}

// rsEncode returns data followed by its parity check bytes.
func rsEncode(data []byte, parity int) []byte {
	out := make([]byte, len(data)+parity)
	copy(out, data)
	if parity == 0 {
		return out
	}
	gen := genPoly(parity)
	for i := 0; i < len(data); i++ {
		coef := out[i]
		if coef == 0 {
			continue
		}
		for j := 1; j <= parity; j++ {
			out[i+j] ^= gfMul(gen[j], coef)
		}
	}
	copy(out, data)
	return out
}

// syndromes returns S[j] = code(α^j) for j = 0..parity-1, treating code[0] as
// the highest-degree coefficient.
func syndromes(code []byte, parity int) []byte {
	s := make([]byte, parity)
	for j := 0; j < parity; j++ {
		var acc byte
		for _, c := range code {
			acc = gfMul(acc, rsExp[j]) ^ c
		}
		s[j] = acc
	}
	return s
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// rsDecode corrects up to parity/2 byte errors of a codeword and returns the
// data part. It reports ErrTooManyErrors when the damage is beyond that (a
// miscorrection is still caught by the caller's CRC).
func rsDecode(code []byte, parity int) ([]byte, error) {
	if parity == 0 {
		return append([]byte(nil), code...), nil
	}
	if len(code) <= parity {
		return nil, ErrTooManyErrors
	}
	n := len(code)
	synd := syndromes(code, parity)
	if allZero(synd) {
		return append([]byte(nil), code[:n-parity]...), nil
	}

	// Berlekamp-Massey: error locator Λ(x) (ascending), roots are the inverses
	// of the error positions' field elements.
	lambda := []byte{1}
	prev := []byte{1}
	L, m := 0, 1
	b := byte(1)
	for step := 0; step < parity; step++ {
		var d byte
		for i := 0; i <= L; i++ {
			if i < len(lambda) && step-i >= 0 {
				d ^= gfMul(lambda[i], synd[step-i])
			}
		}
		if d == 0 {
			m++
			continue
		}
		coef := gfDiv(d, b)
		saved := append([]byte(nil), lambda...)
		if len(lambda) < len(prev)+m {
			lambda = append(lambda, make([]byte, len(prev)+m-len(lambda))...)
		}
		for i := 0; i < len(prev); i++ {
			lambda[i+m] ^= gfMul(coef, prev[i])
		}
		if 2*L <= step {
			L = step + 1 - L
			prev = saved
			b = d
			m = 1
		} else {
			m++
		}
	}
	if 2*L > parity {
		return nil, ErrTooManyErrors
	}

	// Chien search: position p (0-based from the first byte) has field element
	// X = α^(n-1-p); it is an error when Λ(X^-1) = 0.
	var positions []int
	var elements []byte
	for p := 0; p < n; p++ {
		x := rsExp[(n-1-p)%255]
		xInv := gfDiv(1, x)
		var acc byte
		for i := len(lambda) - 1; i >= 0; i-- {
			acc = gfMul(acc, xInv) ^ lambda[i]
		}
		if acc == 0 {
			positions = append(positions, p)
			elements = append(elements, x)
		}
	}
	if len(positions) != L || L == 0 {
		return nil, ErrTooManyErrors
	}

	// Solve for the error magnitudes with the first L syndromes:
	// S[j] = sum_i e_i * X_i^j. Gaussian elimination over GF(256).
	mat := make([][]byte, L)
	for row := 0; row < L; row++ {
		mat[row] = make([]byte, L+1)
		for col := 0; col < L; col++ {
			var v byte = 1
			if row > 0 {
				v = rsExp[int(rsLog[elements[col]])*row%255]
			}
			mat[row][col] = v
		}
		mat[row][L] = synd[row]
	}
	for col := 0; col < L; col++ {
		pivot := -1
		for row := col; row < L; row++ {
			if mat[row][col] != 0 {
				pivot = row
				break
			}
		}
		if pivot < 0 {
			return nil, ErrTooManyErrors
		}
		mat[col], mat[pivot] = mat[pivot], mat[col]
		inv := gfDiv(1, mat[col][col])
		for k := col; k <= L; k++ {
			mat[col][k] = gfMul(mat[col][k], inv)
		}
		for row := 0; row < L; row++ {
			if row == col || mat[row][col] == 0 {
				continue
			}
			factor := mat[row][col]
			for k := col; k <= L; k++ {
				mat[row][k] ^= gfMul(factor, mat[col][k])
			}
		}
	}

	out := append([]byte(nil), code...)
	for i, p := range positions {
		out[p] ^= mat[i][L]
	}
	// Verify: a miscorrection must not look like success.
	if !allZero(syndromes(out, parity)) {
		return nil, ErrTooManyErrors
	}
	return out[:n-parity], nil
}
