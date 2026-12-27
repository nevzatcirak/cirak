package oidccheck

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
)

// HTTPDriver is a user agent made of an HTTP client with a cookie jar: it follows the provider's redirects by hand until one points at the redirect URI, and answers a login form (a form with a
// password field) with the user name and password it was given. The cookies stay for the next walk, so a provider's single sign-on session is what the next walk meets.
type HTTPDriver struct {
	RedirectURI string
	Username    string
	Password    string
	client      *http.Client
}

// NewHTTPDriver makes the driver. base is the client whose transport and timeout it uses (so a test can point it at an httptest server).
func NewHTTPDriver(base *http.Client, redirectURI, user, password string) *HTTPDriver {
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Transport: base.Transport, Timeout: base.Timeout, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &HTTPDriver{RedirectURI: redirectURI, Username: user, Password: password, client: hc}
}

var (
	formRe  = regexp.MustCompile(`(?is)<form\b([^>]*)>(.*?)</form>`)
	attrRe  = regexp.MustCompile(`(?is)\b([a-z_:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	inputRe = regexp.MustCompile(`(?is)<input\b[^>]*>`)
)

func attrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
		v := m[2]
		if v == "" {
			v = m[3]
		}
		out[strings.ToLower(m[1])] = html.UnescapeString(v)
	}
	return out
}

// loginForm finds the form with a password input and returns its action and the fields to send.
func (d *HTTPDriver) loginForm(page string, base *url.URL) (string, url.Values, bool) {
	for _, f := range formRe.FindAllStringSubmatch(page, -1) {
		fields := url.Values{}
		hasPassword := false
		for _, in := range inputRe.FindAllString(f[2], -1) {
			a := attrs(in)
			name := a["name"]
			if name == "" {
				continue
			}
			switch {
			case strings.EqualFold(a["type"], "password"):
				hasPassword = true
				fields.Set(name, d.Password)
			case name == "username":
				fields.Set(name, d.Username)
			case strings.EqualFold(a["type"], "hidden"):
				fields.Add(name, a["value"])
			}
		}
		if !hasPassword {
			continue
		}
		if fields.Get("username") == "" {
			fields.Set("username", d.Username)
		}
		act := attrs("<form " + f[1] + ">")["action"]
		u, err := base.Parse(act)
		if err != nil {
			return "", nil, false
		}
		return u.String(), fields, true
	}
	return "", nil, false
}

// Authorize implements Driver.
func (d *HTTPDriver) Authorize(ctx context.Context, authURL string) (Result, error) {
	var res Result
	next, method, body := authURL, http.MethodGet, url.Values(nil)
	for step := 0; step < 12; step++ {
		var rd *strings.Reader
		if body != nil {
			rd = strings.NewReader(body.Encode())
		} else {
			rd = strings.NewReader("")
		}
		req, err := http.NewRequestWithContext(ctx, method, next, rd)
		if err != nil {
			return res, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := d.client.Do(req)
		if err != nil {
			return res, errors.New("the user agent could not reach the provider")
		}
		page := make([]byte, 0, 1<<14)
		buf := make([]byte, 1<<14)
		for len(page) < 1<<20 {
			n, rerr := resp.Body.Read(buf)
			page = append(page, buf[:n]...)
			if rerr != nil {
				break
			}
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc, err := resp.Request.URL.Parse(resp.Header.Get("Location"))
			if err != nil {
				return res, errors.New("a redirect without a usable Location")
			}
			if sameRedirect(loc, d.RedirectURI) {
				res.Redirect = loc
				return res, nil
			}
			next, method, body = loc.String(), http.MethodGet, nil
			continue
		}
		if resp.StatusCode != 200 {
			return res, errors.New("the provider answered with an error page")
		}
		action, fields, ok := d.loginForm(string(page), resp.Request.URL)
		if !ok {
			return res, errors.New("the page is neither a redirect nor a login form")
		}
		res.LoggedIn = true
		next, method, body = action, http.MethodPost, fields
	}
	return res, errors.New("too many steps")
}

// sameRedirect says the URL the provider sent the browser to is the redirect URI exactly: scheme, host, port and path as configured, whatever its query or fragment (that is the provider's
// answer). A URL that only starts with the redirect URI (a longer path, a longer host or port) is not it.
func sameRedirect(loc *url.URL, want string) bool {
	u := *loc
	u.RawQuery, u.Fragment = "", ""
	return want != "" && u.String() == want
}
