package wsauth

import (
	"strconv"
	"strings"
)

// SetCookie is the whole `Set-Cookie` line of a login cookie: `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, an absolute `Max-Age`, and no `Domain` (a `Domain` would make the
// browser refuse the `__Host-` name). The value must be one this package minted (base64url and one dot); anything else is refused.
func SetCookie(value string) (string, bool) {
	if len(value) < 3 || len(value) > maxToken {
		return "", false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return "", false
		}
	}
	return CookieName + "=" + value + "; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=" + strconv.Itoa(int(CookieTTL.Seconds())), true
}

// pairs splits a `Cookie` request header into its `name=value` pairs, in order. It does not trim a pair's own value; it trims the blanks around a pair.
func pairs(header string) []string {
	var out []string
	for _, p := range strings.Split(header, ";") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// LoginCookie reads the login cookie's value from a `Cookie` request header. Exactly one cookie of that name must be there: none, or two (a script cannot shadow it with a second), is false.
func LoginCookie(header string) (string, bool) {
	var v string
	n := 0
	for _, p := range pairs(header) {
		if name, val, ok := strings.Cut(p, "="); ok && name == CookieName {
			n++
			v = val
		}
	}
	if n != 1 || v == "" {
		return "", false
	}
	return v, true
}

// StripLoginCookie removes every cookie of the login name from a `Cookie` request header and returns the rest (what the application may see). It removes all of them, however many.
func StripLoginCookie(header string) string {
	var keep []string
	for _, p := range pairs(header) {
		if name, _, ok := strings.Cut(p, "="); ok && name == CookieName {
			continue
		}
		if p == CookieName {
			continue
		}
		keep = append(keep, p)
	}
	return strings.Join(keep, "; ")
}
