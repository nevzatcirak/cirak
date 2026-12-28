package console

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
)

// LOGIN-L2b-2 (D161, ADR-031 A4 section 4): the four templates of the console login's write socket (console.login_socket), proxied ONLY to it, with every check of the S5 write surface (Host,
// exact Origin, secret and identity or a session of the gate's own login, the fixed header, Sec-Fetch-Site, no query, application/json, a bounded strict body).
//
//   - /login/test starts a test: the socket makes a one-time test ticket and the answer carries it; the page opens /login/oidc/test?ticket=...
//   - /login/off turns the provider off (refused with login_last_way_in when it would leave no way in).
//   - /login/on turns it on: it needs a test of exactly the current settings, at most ten minutes old, and a **proof**.
//   - /login/link starts a link: the socket makes a link ticket; the page opens /login/oidc/link?ticket=..., a fresh login at the provider whose subject is added.
//
// The proof of `on` and `link` (D161 item 2): from the GitHub (proxy) path, which proves no fresh login, a one-time CODE a shell asked for (`cirak console login code`) in the body; from a session
// of the gate's own login the answer is a fresh login (a step-up), which the gate does not build yet, so those two are refused with the closed word `stepup` (fail closed). `test` and `off`
// need no proof: the first changes nothing a person can sign in with and the second only closes a way, which the invariant refuses when it is the last.
const (
	tmplLoginTest = "/login/test"
	tmplLoginOn   = "/login/on"
	tmplLoginOff  = "/login/off"
	tmplLoginLink = "/login/link"
)

// tmplLoginUnlink removes one linked sign-in: the path names it by the twelve hex digits the page and `status` show (the hash of the issuer and the subject), the body is `{}`, and no proof is
// needed (like `off`, it only closes a way in, and the state refuses the last one). LOGIN-L2b-page.
const tmplLoginUnlink = "/login/unlink/{id}"

var loginUnlinkPath = regexp.MustCompile(`^/login/unlink/([0-9a-f]{12})$`)

func loginTemplate(p string) (string, bool) {
	if loginUnlinkPath.MatchString(p) {
		return tmplLoginUnlink, true
	}
	switch p {
	case tmplLoginTest, tmplLoginOn, tmplLoginOff, tmplLoginLink, tmplLoginConfirm:
		return p, true
	}
	return "", false
}

// loginAction is the closed action word of a login template.
func loginAction(t string) string {
	switch t {
	case tmplLoginOn:
		return "on"
	case tmplLoginOff:
		return "off"
	case tmplLoginLink:
		return "link"
	case tmplLoginConfirm:
		return "confirm"
	case tmplLoginUnlink:
		return "unlink"
	}
	return "test"
}

func loginNeedsProof(t string) bool { return t == tmplLoginOn || t == tmplLoginLink }

var loginCode = regexp.MustCompile(`^[0-9a-f]{20}$`)

// DecodeLoginBody decodes exactly `{}` or `{"code":"<20 hex>"}`: one object, no unknown or duplicate key, no escape, nothing after it.
func DecodeLoginBody(raw []byte) (code string, ok bool) {
	if bytes.IndexByte(raw, '\\') >= 0 {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var v struct {
		Code *string `json:"code"`
	}
	if dec.Decode(&v) != nil {
		return "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false
	}
	// the keys exactly as written (encoding/json matches them case-insensitively, and `null` would pass as an empty object)
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil || probe == nil {
		return "", false
	}
	if v.Code == nil {
		return "", len(probe) == 0
	}
	if _, exact := probe["code"]; !exact || len(probe) != 1 || !loginCode.MatchString(*v.Code) || bytes.Count(raw, []byte(`"code"`)) != 1 {
		return "", false
	}
	return *v.Code, true
}

func encodeLoginBody(code string) []byte {
	if code == "" {
		return []byte("{}")
	}
	return []byte(`{"code":"` + code + `"}`)
}

// loginProofRefusal is the gate's own rule on the proof: "" when the request may go on. A session of the gate's own login (via "oidc") cannot turn on or link until the step-up exists
// (`stepup`); the proxy path needs the code for those two and none for the others (`code`). A body that does not decode is left to canonicalBody (`json`).
func loginProofRefusal(t, via string, raw []byte) string {
	code, ok := DecodeLoginBody(raw)
	if !ok {
		return ""
	}
	if loginNeedsProof(t) {
		if via == "oidc" {
			return "stepup"
		}
		if code == "" {
			return "code"
		}
		return ""
	}
	if code != "" {
		return "code"
	}
	return ""
}

var loginSubHash = regexp.MustCompile(`^[0-9a-f]{12}$`)

var loginTicketShape = regexp.MustCompile(`^[0-9a-f]{32}$`)

// cleanLoginAnswer keeps, of the login socket's answer, `{}` or the one ticket (a success of test or link) and, for a refusal, only the closed error_code and reason.
func cleanLoginAnswer(status int, answer []byte) []byte {
	var in struct {
		Ticket string   `json:"ticket"`
		Linked []string `json:"linked"`
		Code   string   `json:"error_code"`
		Reason string   `json:"reason"`
	}
	_ = json.Unmarshal(answer, &in)
	out := map[string]any{}
	if status >= 200 && status < 300 {
		if loginTicketShape.MatchString(in.Ticket) {
			out["ticket"] = in.Ticket
		}
		var hashes []string // the hashes of the linked subjects, for the page (FIX-2234); never a subject
		for _, h := range in.Linked {
			if len(hashes) < 3 && loginSubHash.MatchString(h) {
				hashes = append(hashes, h)
			}
		}
		if len(hashes) > 0 {
			out["linked"] = hashes
		}
	} else {
		if closedCode.MatchString(in.Code) {
			out["error_code"] = in.Code
		}
		if closedReason.MatchString(in.Reason) {
			out["reason"] = in.Reason
		}
	}
	b, _ := json.Marshal(out)
	return b
}
