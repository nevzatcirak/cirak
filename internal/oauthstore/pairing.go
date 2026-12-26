package oauthstore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"io"
	"strings"
	"sync"
	"time"
)

// Crockford base32 without I, L, O, U: 32 symbols, 5 bits each; 10 characters are 50 bits (ADR-039 section 4 (B)).
const (
	crockford  = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	CodeLength = 10
	MaxTries   = 3
	CodeLife   = 10 * time.Minute
)

// NewPairingCode draws a code from r (the system CSPRNG in production).
func NewPairingCode(r io.Reader) (string, error) {
	b := make([]byte, CodeLength)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	var sb strings.Builder
	for _, v := range b {
		sb.WriteByte(crockford[int(v)&31]) // 256 is a multiple of 32: no modulo bias
	}
	return sb.String(), nil
}

// Pairing holds, in memory only, the codes that `cirak oauth pair` issued: each bound to one pending request, kept as a keyed hash (the key is per process and never written), spendable once,
// and invalidated by the third wrong try counted for the code across every source. A code is never written to the store.
type Pairing struct {
	mu    sync.Mutex
	key   [32]byte
	now   func() time.Time
	codes map[string]*pairCode // by request id
}

type pairCode struct {
	mac     [32]byte
	expires time.Time
	wrong   int
	dead    bool
}

func NewPairing(now func() time.Time) *Pairing {
	p := &Pairing{now: now, codes: map[string]*pairCode{}}
	_, _ = io.ReadFull(rand.Reader, p.key[:])
	return p
}

func (p *Pairing) mac(code string) [32]byte {
	m := hmac.New(sha256.New, p.key[:])
	m.Write([]byte(strings.ToUpper(code)))
	var out [32]byte
	copy(out[:], m.Sum(nil))
	return out
}

// Issue binds code to requestID. A second Issue for the same request replaces the first.
func (p *Pairing) Issue(requestID, code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes[requestID] = &pairCode{mac: p.mac(code), expires: p.now().Add(CodeLife)}
}

// Result of a Spend.
type Result int

const (
	Accepted    Result = iota
	Wrong              // refused, and nothing says which part was wrong
	Invalidated        // this wrong try was the third: the code and its request are dead (the caller records it with Store.RecordInvalidated)
)

// Spend checks code for requestID. The right code is accepted once; a wrong one counts, whatever the source, and the third kills the code. A code for another request, an expired one and a
// dead one are all answered Wrong, the same word.
func (p *Pairing) Spend(requestID, code string) Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.codes[requestID]
	if c == nil || c.dead || !p.now().Before(c.expires) {
		return Wrong
	}
	m := p.mac(code)
	if subtle.ConstantTimeCompare(m[:], c.mac[:]) == 1 {
		delete(p.codes, requestID)
		return Accepted
	}
	c.wrong++
	if c.wrong >= MaxTries {
		c.dead = true
		return Invalidated
	}
	return Wrong
}
