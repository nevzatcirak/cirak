package machine

import (
	"crypto/ed25519"
	"math/big"
)

// A machine's key must be a canonical point of the prime-order subgroup of Ed25519 (FIX-2243, review #2248 P2-1). A key of small order (the identity, y = 0, the order-8 points) lets ANY
// process forge a signature that crypto/ed25519 accepts for every message: R = the base point, S = 1 verifies under the identity. The standard library has no check for it, so it is made here
// with math/big: decode the point (refusing y >= p and a sign bit on x = 0), and refuse it when eight times the point is the identity.

var (
	edP = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	edD = func() *big.Int {
		d := new(big.Int).Mul(big.NewInt(-121665), new(big.Int).ModInverse(big.NewInt(121666), edP))
		return d.Mod(d, edP)
	}()
	edSqrt = func() *big.Int { // sqrt(-1) = 2^((p-1)/4)
		e := new(big.Int).Rsh(new(big.Int).Sub(edP, big.NewInt(1)), 2)
		return new(big.Int).Exp(big.NewInt(2), e, edP)
	}()
)

type edPoint struct{ x, y *big.Int }

func edDecode(k []byte) (edPoint, bool) {
	if len(k) != ed25519.PublicKeySize {
		return edPoint{}, false
	}
	b := make([]byte, 32)
	for i := range b { // little endian to big endian
		b[31-i] = k[i]
	}
	sign := b[0] >> 7
	b[0] &= 0x7f
	y := new(big.Int).SetBytes(b)
	if y.Cmp(edP) >= 0 { // a non-canonical encoding
		return edPoint{}, false
	}
	// x^2 = (y^2 - 1) / (d y^2 + 1)
	y2 := new(big.Int).Mul(y, y)
	u := new(big.Int).Mod(new(big.Int).Sub(y2, big.NewInt(1)), edP)
	v := new(big.Int).Mod(new(big.Int).Add(new(big.Int).Mul(edD, y2), big.NewInt(1)), edP)
	x2 := new(big.Int).Mod(new(big.Int).Mul(u, new(big.Int).ModInverse(v, edP)), edP)
	x := new(big.Int).Exp(x2, new(big.Int).Rsh(new(big.Int).Add(edP, big.NewInt(3)), 3), edP)
	if new(big.Int).Mod(new(big.Int).Mul(x, x), edP).Cmp(x2) != 0 {
		x.Mod(x.Mul(x, edSqrt), edP)
		if new(big.Int).Mod(new(big.Int).Mul(x, x), edP).Cmp(x2) != 0 {
			return edPoint{}, false // not on the curve
		}
	}
	if x.Sign() == 0 && sign == 1 {
		return edPoint{}, false
	}
	if uint(x.Bit(0)) != uint(sign) {
		x.Sub(edP, x)
	}
	return edPoint{x, y}, true
}

// edAdd is the twisted Edwards addition for a = -1 (complete for the points of this curve).
func edAdd(a, b edPoint) edPoint {
	xy := new(big.Int).Mul(new(big.Int).Mul(a.x, b.x), new(big.Int).Mul(a.y, b.y))
	dxy := new(big.Int).Mod(new(big.Int).Mul(edD, xy), edP)
	nx := new(big.Int).Add(new(big.Int).Mul(a.x, b.y), new(big.Int).Mul(b.x, a.y))
	dx := new(big.Int).Add(big.NewInt(1), dxy)
	ny := new(big.Int).Add(new(big.Int).Mul(a.y, b.y), new(big.Int).Mul(a.x, b.x))
	dy := new(big.Int).Sub(big.NewInt(1), dxy)
	dx.Mod(dx, edP)
	dy.Mod(dy, edP)
	x := new(big.Int).Mod(new(big.Int).Mul(nx, new(big.Int).ModInverse(dx, edP)), edP)
	y := new(big.Int).Mod(new(big.Int).Mul(ny, new(big.Int).ModInverse(dy, edP)), edP)
	return edPoint{x, y}
}

// ValidPublicKey says whether k may be a machine's key: 32 bytes, a canonical point on the curve, and not of small order.
func ValidPublicKey(k ed25519.PublicKey) bool {
	p, ok := edDecode(k)
	if !ok {
		return false
	}
	for i := 0; i < 3; i++ { // 8 * P
		p = edAdd(p, p)
	}
	return !(p.x.Sign() == 0 && p.y.Cmp(big.NewInt(1)) == 0)
}
