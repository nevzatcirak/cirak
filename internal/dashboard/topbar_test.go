package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-031 S2: the top bar shows the gate's X-Cirak-Operator, escaped, and nothing when the
// header is absent (the loopback case).
func TestTopBarOperatorEscapedAndAbsent(t *testing.T) {
	h := NewHandler(NullSource{}, nil)
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Cirak-Operator", `<script>alert(1)</script>`)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if strings.Contains(body, `<script>alert(1)</script>`) {
		t.Fatal("the operator reached the page unescaped")
	}
	if !strings.Contains(body, `id="operator"`) || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("the escaped operator is not in the top bar: %s", body)
	}

	r2 := httptest.NewRequest("GET", "/", nil)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if strings.Contains(w2.Body.String(), `id="operator"`) {
		t.Fatal("an absent operator still rendered the top-bar identity")
	}
}

// R769 P3-2 (#771/#772): the dashboard trusts X-Cirak-Operator on its own listener, so the rendered value is bounded: a
// header longer than the cap is cut (at a character boundary) and is still escaped.
func TestTopBarOperatorIsBounded(t *testing.T) {
	h := NewHandler(NullSource{}, nil)
	long := strings.Repeat("a", 5000) + "<b>tail-marker</b>"
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Cirak-Operator", long)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if strings.Contains(body, strings.Repeat("a", operatorMaxBytes+1)) || strings.Contains(body, "tail-marker") {
		t.Fatalf("an unbounded operator reached the page (%d bytes)", len(body))
	}
	if !strings.Contains(body, `id="operator"`) || !strings.Contains(body, strings.Repeat("a", operatorMaxBytes)) {
		t.Fatalf("the bounded operator is missing from the top bar")
	}
	// a multi-byte value is cut on a character boundary, never inside one
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.Header.Set("X-Cirak-Operator", strings.Repeat("\u00e9", 200))
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if strings.ContainsRune(w2.Body.String(), '\uFFFD') {
		t.Fatal("the operator was cut inside a character")
	}
}
