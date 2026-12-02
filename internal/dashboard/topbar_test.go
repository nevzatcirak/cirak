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
