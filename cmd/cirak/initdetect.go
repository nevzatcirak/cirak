package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-029 slice S2 (decisions A and B): detection instead of questions. Everything that touches the host is an
// injected dependency of initDeps; nothing here opens a connection except through the injected probe, and nothing
// sends a credential before the unauthenticated probe answered AND the owner of the listener is known to be the
// invoking user.

// ownerState says who owns the TCP listener on a loopback port.
type ownerState int

const (
	ownerNone    ownerState = iota // nothing listens on the port
	ownerSame                      // a listener owned by the invoking uid
	ownerForeign                   // a listener owned by another uid
	ownerUnknown                   // a listener whose owner could not be determined
)

// detectFirstPort and detectLastPort bound the loopback ports searched for an OpenCode server: the default 4096,
// then the neighbours a second instance picks.
const (
	detectFirstPort = 4096
	detectLastPort  = 4110
	listenFirstPort = 8080
	listenLastPort  = 8179
)

// ocCandidate is one detected OpenCode server.
type ocCandidate struct {
	url   string
	port  int
	owner ownerState
	res   openCodeProbe
}

// detectOpenCodeCandidates probes, with NO credential, every loopback port in range whose listener is the invoking
// user's (or whose owner cannot be told). A listener of another user is only reported: it is never probed, never
// selected (the root OpenCode on :4096 rule). A probe answer of "reachable" or "asks for credentials" is the
// OpenCode signature (the bounded GET /session/status of the Bridge's own client).
func (w *wizard) detectOpenCodeCandidates(ctx context.Context) (cands []ocCandidate, foreign []int) {
	if w.d.listenOwner == nil {
		return nil, nil
	}
	for port := detectFirstPort; port <= detectLastPort; port++ {
		switch st := w.d.listenOwner(port); st {
		case ownerForeign:
			foreign = append(foreign, port)
		case ownerSame, ownerUnknown:
			u := "http://127.0.0.1:" + strconv.Itoa(port)
			if res := w.d.probe(ctx, u, "", ""); res.Reachable || res.Unauthorized {
				cands = append(cands, ocCandidate{url: u, port: port, owner: st, res: res})
			}
		}
	}
	return cands, foreign
}

// normalizeOpenCodeURL adds http:// to a scheme-less loopback host:port (#117 item 2). Anything else is returned
// unchanged and left to validateOpenCodeURL.
func normalizeOpenCodeURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || strings.Contains(v, "://") {
		return v
	}
	for _, h := range []string{"127.0.0.1:", "localhost:", "[::1]:"} {
		if strings.HasPrefix(v, h) {
			return "http://" + v
		}
	}
	return v
}

// parseOpenCodeURL normalizes and validates a URL the user gave (flag, environment or the interview).
func parseOpenCodeURL(raw string) (string, error) {
	v := normalizeOpenCodeURL(raw)
	if err := validateOpenCodeURL(v); err != nil {
		return "", err
	}
	return v, nil
}

// askOpenCodeURL asks until the answer is a valid loopback OpenCode URL (three tries, then the setup stops).
func (w *wizard) askOpenCodeURL() (string, error) {
	return w.askOpenCodeURLWithDefault(defaultOpenCode)
}

func (w *wizard) askOpenCodeURLWithDefault(def string) (string, error) {
	for attempt := 1; attempt <= 3; attempt++ {
		v, err := w.ask("OpenCode URL", def)
		if err != nil {
			return "", err
		}
		u, perr := parseOpenCodeURL(v)
		if perr == nil {
			return u, nil
		}
		w.say("OpenCode: that is not a valid OpenCode base URL (loopback http or https only; no credentials, path, query or fragment); try again")
	}
	return "", usagef("no valid OpenCode URL after three tries; nothing was written")
}

// ---- production: the listener owner from /proc/net/tcp ----

// productionListenOwner reads the LISTEN sockets of /proc/net/tcp and tcp6 (the uid column is the socket owner's).
// A host without /proc answers ownerUnknown for every port.
func productionListenOwner(euid int) func(port int) ownerState {
	return func(port int) ownerState {
		out, readAny := ownerNone, false
		for _, f := range []string{"tcp", "tcp6"} {
			data, err := readCapped(filepath.Join("/proc", "net", f), procNetCap)
			if err != nil {
				continue
			}
			readAny = true
			switch procNetOwner(string(data), port, euid) {
			case ownerForeign:
				return ownerForeign
			case ownerSame:
				out = ownerSame
			}
		}
		if !readAny {
			return ownerUnknown
		}
		return out
	}
}

// procNetOwner scans the text of /proc/net/tcp (or tcp6) for a LISTEN socket on port bound to loopback or to the
// wildcard address, and says whether its owner uid is euid. A foreign listener wins over an owned one.
func procNetOwner(text string, port, euid int) ownerState {
	out := ownerNone
	for i, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 || f[3] != "0A" {
			continue
		}
		addr, p, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(p, 16, 32); err != nil || int(n) != port {
			continue
		}
		switch addr {
		case "0100007F", "00000000", // 127.0.0.1, 0.0.0.0
			"00000000000000000000000001000000", "00000000000000000000000000000000", // ::1, ::
			"0000000000000000FFFF00000100007F": // ::ffff:127.0.0.1
		default:
			continue
		}
		uid, err := strconv.Atoi(f[7])
		switch {
		case err != nil:
			return ownerUnknown
		case uid != euid:
			return ownerForeign
		default:
			out = ownerSame
		}
	}
	return out
}

// freeLoopbackPort is the first loopback port from start that can be bound now.
func freeLoopbackPort(start int) (int, error) {
	for p := start; p <= listenLastPort; p++ {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}
		_ = l.Close()
		return p, nil
	}
	return 0, errors.New("no free loopback port found")
}

// ---- the interview pieces ----

// currentDirRoot is the default workspace root: the canonical current directory.
func (w *wizard) currentDirRoot() string {
	if w.d.getwd == nil {
		return ""
	}
	wd, err := w.d.getwd()
	if err != nil || wd == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(wd); err == nil {
		return r
	}
	return wd
}

func canonical(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// broadRoot says why a workspace root is too wide to be taken without a confirmation: "/" is refused outright,
// the home directory itself needs a typed yes.
func (w *wizard) broadRoot(root string) (refuse, confirm string) {
	if filepath.Clean(root) == string(filepath.Separator) {
		return "is the filesystem root: refused", ""
	}
	if home, err := w.d.home(); err == nil && home != "" && canonical(root) == canonical(home) {
		return "", "is your home directory"
	}
	return "", ""
}

// askRoot asks for the workspace root (default: the current directory) until it is acceptable.
func (w *wizard) askRoot() (string, error) {
	def := w.currentDirRoot()
	for attempt := 1; attempt <= 5; attempt++ {
		v, err := w.ask("Workspace root", def)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(v) {
			w.say("workspace root: that is not an absolute path; try again")
			continue
		}
		ok, err := w.confirmBroad(v)
		if err != nil {
			return "", err
		}
		if ok {
			return v, nil
		}
	}
	return "", usagef("no acceptable workspace root; nothing was written")
}

// confirmBroad applies the broad-root rule to one root: false means "ask again".
func (w *wizard) confirmBroad(root string) (bool, error) {
	refuse, confirm := w.broadRoot(root)
	switch {
	case refuse != "":
		w.say("workspace root %s: %s", root, refuse)
		return false, nil
	case confirm != "":
		w.say("workspace root %s %s: every session under it becomes reachable.", root, confirm)
		v, err := w.ask("Type yes to use it anyway", "")
		if err != nil {
			return false, err
		}
		if v != "yes" {
			return false, nil
		}
		if w.broadOK == nil {
			w.broadOK = map[string]bool{}
		}
		w.broadOK[root] = true
	}
	return true, nil
}

// checkBroadRoots applies the same rule to the roots that came from flags. --yes cannot confirm.
func (w *wizard) checkBroadRoots() error {
	for _, r := range w.o.roots {
		refuse, confirm := w.broadRoot(r)
		switch {
		case refuse != "":
			return fmt.Errorf("--root %s: %s; nothing was written", r, refuse)
		case confirm != "" && !w.broadOK[r]:
			if w.o.yes || !w.d.isTTY {
				return usagef("--root %s %s (the home directory): a root that wide must be confirmed by typing yes in the interview; --yes cannot confirm it", r, confirm)
			}
			ok, err := w.confirmBroad(r)
			if err != nil {
				return err
			}
			if !ok {
				return usagef("--root %s was not confirmed; nothing was written", r)
			}
		}
	}
	return nil
}

// resolveListen picks the listen address: the flag, else the first free loopback port from 8080.
func (w *wizard) resolveListen() {
	if w.o.listen != "" {
		w.listen = w.o.listen
		return
	}
	if w.d.freePort != nil {
		if p, err := w.d.freePort(listenFirstPort); err == nil {
			w.listen = net.JoinHostPort("127.0.0.1", strconv.Itoa(p))
			return
		}
	}
	w.listen = defaultListen
}

// ---- OpenCode URL and credentials ----

// resolveOpenCode decides the OpenCode URL (flag, environment, detection, the interview, the default) and, when
// the server asks for credentials, finds and VALIDATES them. It returns an error, with nothing written, when the
// server asks for credentials that cannot be validated.
func (w *wizard) resolveOpenCode() error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	// every resolution starts from nothing approved: an edit of the line must never inherit a previous choice
	w.urlExplicit, w.sendFile, w.sendTyped, w.sendState, w.sendUID = false, false, false, ownerNone, -1
	explicit := w.o.opencodeURL
	if explicit == "" {
		explicit = w.d.getenv("OPENCODE_URL")
	}
	typed := false
	if w.typedURL != "" {
		// the summary's edit is a URL typed at the interview: it wins over the flag, and is never explicit
		explicit, typed = w.typedURL, true
	}
	var res openCodeProbe
	switch {
	case explicit != "":
		u, err := parseOpenCodeURL(explicit)
		if err != nil {
			return err
		}
		w.chooseServer(u, "explicit")
		w.urlExplicit = !typed
		res = w.d.probe(ctx, u, "", "")
	default:
		found, foreign := w.detectOpenCodeCandidates(ctx)
		// ADR-029 B: only a server whose listener is owned by the invoking user is selected automatically. A
		// server whose owner cannot be determined (no /proc on this host) answered, but the user must choose it.
		var cands, unverified []ocCandidate
		for _, c := range found {
			if c.owner == ownerSame {
				cands = append(cands, c)
			} else {
				unverified = append(unverified, c)
			}
		}
		for _, p := range foreign {
			w.say("OpenCode: a server on 127.0.0.1:%d is owned by another user; it is not used (pass --opencode-url to use it deliberately)", p)
		}
		for _, c := range unverified {
			w.say("OpenCode: a server answered on %s but its owner could not be verified; it is not selected automatically (use --opencode-url to use it deliberately)", c.url)
		}
		switch {
		case len(cands) == 1:
			c := cands[0]
			w.ocURL, w.ocPort, w.ocOwner, res = c.url, c.port, c.owner, c.res
			w.ocNote = ownerNote("", c.owner)
			w.say("OpenCode: found %s (%s)", c.url, w.ocNote)
		case len(cands) > 1:
			if w.o.yes || !w.d.isTTY {
				var names []string
				for _, c := range cands {
					names = append(names, "127.0.0.1:"+strconv.Itoa(c.port))
				}
				return fmt.Errorf("several OpenCode servers answer on loopback (%s); pass --opencode-url to choose one; nothing was written", strings.Join(names, ", "))
			}
			c, err := w.chooseCandidate(cands)
			if err != nil {
				return err
			}
			w.ocURL, w.ocPort, w.ocOwner, res = c.url, c.port, c.owner, c.res
			w.ocNote = ownerNote("", c.owner)
		case len(unverified) > 0 && (w.o.yes || !w.d.isTTY):
			var names []string
			for _, c := range unverified {
				names = append(names, "127.0.0.1:"+strconv.Itoa(c.port))
			}
			return fmt.Errorf("an OpenCode server answered on loopback (%s) but its owner could not be verified, so it is not selected automatically; pass --opencode-url to use it deliberately; nothing was written", strings.Join(names, ", "))
		case len(unverified) > 0:
			// no default: Enter does not select it, the user types the URL they mean
			u, err := w.askOpenCodeURLWithDefault("")
			if err != nil {
				return err
			}
			w.chooseServer(u, "explicit")
			res = w.d.probe(ctx, u, "", "")
		case len(foreign) > 0 && (w.o.yes || !w.d.isTTY):
			return errors.New("the only OpenCode server found is owned by another user; pass --opencode-url to use it deliberately; nothing was written")
		case w.o.yes || !w.d.isTTY:
			w.chooseServer(defaultOpenCode, "default")
			res = w.d.probe(ctx, w.ocURL, "", "")
		default:
			u, err := w.askOpenCodeURL()
			if err != nil {
				return err
			}
			w.chooseServer(u, "explicit")
			res = w.d.probe(ctx, u, "", "")
		}
	}
	return w.resolveCredentials(ctx, res)
}

func (w *wizard) chooseCandidate(cands []ocCandidate) (ocCandidate, error) {
	w.say("OpenCode: several servers answer on loopback:")
	for i, c := range cands {
		w.say("  [%d] %s", i+1, c.url)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		v, err := w.ask("Which one", "1")
		if err != nil {
			return ocCandidate{}, err
		}
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= len(cands) {
			return cands[n-1], nil
		}
		w.say("answer a number from 1 to %d", len(cands))
	}
	return ocCandidate{}, usagef("no OpenCode server chosen; nothing was written")
}

// resolveCredentials reports the state of the unauthenticated probe and, when the server asks for credentials,
// validates one source: the environment's username and password file, else (interactive) a typed pair, at most
// three tries. A credential that is not accepted is an error: no config is written.
func (w *wizard) resolveCredentials(ctx context.Context, res openCodeProbe) error {
	switch {
	case res.Reachable:
		w.say("OpenCode: reachable at %s (version: unknown)", config.RedactURL(w.ocURL))
		return nil
	case !res.Unauthorized:
		w.say("OpenCode: not reachable at %s. Check it with: systemctl --user status opencode", config.RedactURL(w.ocURL))
		return nil
	}
	w.say("OpenCode: reachable at %s and it asks for credentials", config.RedactURL(w.ocURL))
	user, pwFile := w.credentialSource()
	if err := w.authorizeCredential(user != "" && pwFile != ""); err != nil {
		return err
	}
	rejected := false
	if user != "" && pwFile != "" {
		pw, err := readSecret(func(k string) string {
			if k == "OPENCODE_SERVER_PASSWORD_FILE" {
				return pwFile
			}
			return ""
		}, "OPENCODE_SERVER_PASSWORD")
		src := w.passwordFileSource()
		if err != nil {
			w.say("OpenCode: the password file named by %s is not usable: %v", src, unwrapErr(err))
			rejected = true
		} else {
			// the owner is read again right before the credential leaves this process (#653 P3-1)
			if oerr := w.recheckOwner(false); oerr != nil {
				return oerr
			}
			if w.d.probe(ctx, w.ocURL, user, pw).Reachable {
				w.ocUser, w.ocPwFile = user, pwFile
				w.say("OpenCode: reachable with the credentials of OPENCODE_SERVER_USERNAME and %s (version: unknown)", src)
				return nil
			}
			w.say("OpenCode: the credentials of OPENCODE_SERVER_USERNAME and %s were not accepted", src)
			rejected = true
		}
	}
	if w.o.yes || !w.d.isTTY {
		if rejected {
			return errors.New("OpenCode did not accept the credentials of OPENCODE_SERVER_USERNAME and OPENCODE_SERVER_PASSWORD_FILE; nothing was written")
		}
		return errors.New("OpenCode asks for credentials: set OPENCODE_SERVER_USERNAME and OPENCODE_SERVER_PASSWORD_FILE (a 0600 file) and run again; nothing was written")
	}
	// a typed password has its own approval: an explicit file that was rejected does not carry over (#674 F3)
	if err := w.authorizeTyped(); err != nil {
		return err
	}
	prev := "opencode"
	for attempt := 1; attempt <= 3; attempt++ {
		u, err := w.ask("OpenCode username", prev)
		if err != nil {
			return err
		}
		prev = u
		fmt.Fprint(w.d.stdout, "OpenCode password (hidden): ")
		pw, err := w.d.readPassword(w.in)
		fmt.Fprintln(w.d.stdout)
		if err != nil {
			return err
		}
		if pw != "" {
			// the owner is read again right before the credential leaves this process (R649-FIX-1, P3-1)
			if err := w.recheckOwner(true); err != nil {
				return err
			}
		}
		if pw != "" && w.d.probe(ctx, w.ocURL, u, pw).Reachable {
			w.ocUser, w.typedPw = u, pw
			w.say("OpenCode: reachable with the credentials (version: unknown)")
			return nil
		}
		w.say("OpenCode: the credentials were not accepted (attempt %d of 3)", attempt)
	}
	return errors.New("OpenCode did not accept the credentials after three tries; nothing was written")
}

// ---- the summary screen ----

// summaryPrompt is the last line of the summary; its wording is part of the golden test.
const summaryPrompt = "Press Enter to accept, or type the name of a line to change (opencode, root, sessions, listen): "

func (w *wizard) summaryText() string {
	var b strings.Builder
	row := func(name, value string) { fmt.Fprintf(&b, "  %-12s %s\n", name, value) }
	b.WriteString("Setup summary\n")
	note := w.ocNote
	if note == "default" {
		note = "default, not verified"
	}
	row("opencode", fmt.Sprintf("%s (%s)", config.RedactURL(w.ocURL), note))
	for _, line := range w.routingSummaryLines() {
		b.WriteString(line + "\n")
	}
	if w.d.uid == 0 {
		row("owner", "root")
	}
	cred := "none needed"
	switch {
	case w.typedPw != "":
		cred = "password file " + w.pwPath + " (new)"
	case w.ocPwFile != "":
		cred = "password file " + w.ocPwFile
	}
	row("credentials", cred)
	row("root", strings.Join(w.o.roots, ", "))
	if len(w.o.sessions) > 0 {
		row("sessions", strings.Join(w.o.sessions, ", "))
	} else {
		row("sessions", "every session under the root (root admission)")
	}
	row("listen", w.listen)
	if w.claudeLine != "" {
		row("claude code", w.claudeLine)
	}
	row("config", w.cfgPath)
	tok := "new file"
	if _, err := os.Lstat(w.tokenPath); err == nil {
		tok = "existing file"
	}
	row("token", fmt.Sprintf("%s (%s, expires %s)", w.tokenPath, tok, w.expires.Format(time.RFC3339)))
	svc := w.svcKind
	if svc == "" {
		svc = "none"
	}
	row("service", svc)
	if w.claudeWarn != "" {
		b.WriteString(w.claudeWarn + "\n")
	}
	return b.String()
}

// confirmSummary shows the summary and loops until the user presses Enter. A line name edits that one item.
func (w *wizard) confirmSummary() error {
	for round := 0; round < 20; round++ {
		fmt.Fprint(w.d.stdout, w.summaryText())
		fmt.Fprint(w.d.stdout, summaryPrompt)
		line, err := w.in.ReadString('\n')
		if err != nil && line == "" {
			return errors.New("input ended before the summary was accepted; nothing was written")
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			fmt.Fprintln(w.d.stdout)
			return nil
		case "opencode":
			u, err := w.askOpenCodeURL()
			if err != nil {
				return err
			}
			w.typedURL = u
			w.ocUser, w.ocPwFile, w.typedPw = "", "", ""
			if err := w.resolveOpenCode(); err != nil {
				return err
			}
		case "root":
			r, err := w.askRoot()
			if err != nil {
				return err
			}
			old := w.o.roots
			w.o.roots = []string{r}
			if err := w.rejectUnsafePaths(); err != nil {
				w.o.roots = old
				w.say("%v", err)
				continue
			}
			if err := w.checkRoots(); err != nil {
				w.o.roots = old
				w.say("%v", err)
			}
		case "sessions":
			ids, err := w.askList("Native session ID to restrict the connector to (none: every session under the root)")
			if err != nil {
				return err
			}
			w.o.sessions = ids
		case "listen":
			v, err := w.ask("Listen address (loopback)", w.listen)
			if err != nil {
				return err
			}
			if err := security.ValidateListen(v, w.o.remote); err != nil {
				w.say("listen address: %v; unchanged", err)
				continue
			}
			w.listen = v
		default:
			w.say("unknown line; type one of: opencode, root, sessions, listen, or press Enter")
		}
	}
	return errors.New("the summary was edited too many times; nothing was written")
}

// openCodeURLText shows a URL in a diagnostic: the redacted form for a well-formed URL (userinfo hidden), the
// text itself when it is not a URL and cannot carry a credential, and a fixed phrase otherwise.
func openCodeURLText(raw string) string {
	if r := config.RedactURL(raw); !strings.HasPrefix(r, "set (not shown") {
		return r
	}
	return "value not shown"
}

// ---- the owner rule for every credential (R649-FIX-1, #653 P2-1 and P3-1) ----

// urlPort is the TCP port of a validated loopback OpenCode URL: the one in the URL, else the scheme's default.
func urlPort(raw string) (int, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return 0, false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		return n, err == nil && n > 0 && n < 65536
	}
	switch u.Scheme {
	case "http":
		return 80, true
	case "https":
		return 443, true
	}
	return 0, false
}

// ownerNote words who owns the listener of a chosen server, for the summary and the "found" line.
func ownerNote(how string, st ownerState) string {
	var o string
	switch st {
	case ownerSame:
		o = "owned by you"
	case ownerForeign:
		o = "owned by another user"
	case ownerUnknown:
		o = "owner not verified"
	default:
		o = "not listening yet"
	}
	if how == "" {
		return o
	}
	return how + ", " + o
}

// ownerNow reads who owns the listener of the chosen server right now. A port that cannot be derived or a host
// without an owner lookup is ownerUnknown, never an assumed owner.
func (w *wizard) ownerNow() ownerState {
	if w.ocPort == 0 || w.d.listenOwner == nil {
		return ownerUnknown
	}
	return w.d.listenOwner(w.ocPort)
}

// chooseServer fixes an explicit, typed or default URL and reads the owner of its listener. An explicit URL
// selects a server deliberately (ADR-029 B), it does not waive the credential rule.
func (w *wizard) chooseServer(u, how string) {
	w.ocURL = u
	w.ocPort, _ = urlPort(u)
	w.ocOwner = w.ownerNow()
	w.ocNote = ownerNote(how, w.ocOwner)
}

// credentialOwnerCheck is the rule "never send a credential unless the socket owner is the invoking uid": it is
// applied to every server, detected or explicit, before a credential is asked for or read.
func (w *wizard) credentialOwnerCheck() error {
	switch st := w.ownerNow(); st {
	case ownerSame:
		return nil
	case ownerForeign:
		return fmt.Errorf("OpenCode at %s asks for credentials, but its listener is owned by another user, so none were sent; configure the credential manually (harness.opencode.username and password_file in the config file), use an OpenCode server owned by you, or choose this one deliberately with --opencode-url (and --opencode-password-file, or a typed password you confirm); nothing was written", config.RedactURL(w.ocURL))
	default:
		return fmt.Errorf("OpenCode at %s asks for credentials, but its owner could not be verified as you (no owner lookup on this host, or the listener is gone), so none were sent; configure the credential manually (harness.opencode.username and password_file in the config file) or use an OpenCode server owned by you that this host can verify; nothing was written", config.RedactURL(w.ocURL))
	}
}

// recheckOwner reads the owner again immediately before a credential-bearing probe: a listener that changed hands
// since the server was chosen receives nothing.
func (w *wizard) recheckOwner(typed bool) error {
	if st := w.ownerNow(); st != ownerSame {
		approved := w.sendFile
		if typed {
			approved = w.sendTyped
		}
		if approved && st == w.sendState && w.ownerUIDNow() == w.sendUID {
			return nil // the operator chose this listener and the same owner still holds it (D40)
		}
		if w.ocOwner == ownerSame {
			return fmt.Errorf("the owner of the OpenCode listener on port %d changed since it was chosen; no credential was sent; nothing was written", w.ocPort)
		}
		return w.credentialOwnerCheck()
	}
	return nil
}

// credentialSource is the OpenCode user name and password file the operator named: --opencode-password-file (or the
// environment's OPENCODE_SERVER_PASSWORD_FILE) and OPENCODE_SERVER_USERNAME, "opencode" when only the flag names a
// file. Either is "" when no explicit source exists.
func (w *wizard) credentialSource() (user, pwFile string) {
	user, pwFile = w.d.getenv("OPENCODE_SERVER_USERNAME"), w.d.getenv("OPENCODE_SERVER_PASSWORD_FILE")
	if w.o.opencodePwFile != "" {
		pwFile = w.o.opencodePwFile
		if user == "" {
			user = "opencode"
		}
	}
	return user, pwFile
}

// authorizeCredential is the owner rule for a credential-bearing probe, as amended by D40. A listener owned by the
// invoking uid is always fine. A listener of another uid (or one whose owner cannot be verified) receives a
// credential only when the operator chose BOTH the URL (--opencode-url or OPENCODE_URL) and the credential source
// (a password file), after a one-line notice; or when the URL is explicit and the operator confirms a typed
// password with y/N on a terminal. An auto-detected or typed-at-the-question server never receives one.
func (w *wizard) authorizeCredential(explicitSource bool) error {
	st := w.ownerNow()
	if st == ownerSame {
		return nil
	}
	if w.ocOwner == ownerSame {
		// the listener looked like the invoking user's when it was chosen and has changed hands since: that is
		// not a choice the operator made, so nothing is sent (R649-FIX-1 stays)
		return fmt.Errorf("the owner of the OpenCode listener on port %d changed since it was chosen; no credential was sent; nothing was written", w.ocPort)
	}
	who := "is owned by another user"
	if st != ownerForeign {
		who = "answers but its owner could not be verified"
	}
	switch {
	case w.urlExplicit && explicitSource:
		w.sendFile, w.sendState, w.sendUID = true, st, w.ownerUIDNow()
		w.say("OpenCode: the listener at %s %s; you chose both the URL and the credential source, so the credential is sent (D40)", config.RedactURL(w.ocURL), who)
		return nil
	case w.urlExplicit && !w.o.yes && w.d.isTTY:
		return w.confirmTyped(st, who)
	}
	return w.credentialOwnerCheck()
}

// confirmTyped asks the y/N (default no) before a typed password may go to a listener that is not the invoking
// user's, and records the approval for the typed password only.
func (w *wizard) confirmTyped(st ownerState, who string) error {
	ans, err := w.ask(fmt.Sprintf("OpenCode at %s %s. Send the password you type to it? [y/N]", config.RedactURL(w.ocURL), who), "n")
	if err != nil {
		return err
	}
	if a := strings.ToLower(strings.TrimSpace(ans)); a == "y" || a == "yes" {
		w.sendTyped, w.sendState, w.sendUID = true, st, w.ownerUIDNow()
		return nil
	}
	return errors.New("no credential was sent to a listener of another user; nothing was written")
}

// authorizeTyped is the gate before the first typed attempt. An approval of the FILE credential does not cover a
// typed password: the operator is asked again (explicit URL, a terminal, no --yes), otherwise it is refused.
func (w *wizard) authorizeTyped() error {
	st := w.ownerNow()
	if st == ownerSame {
		return nil
	}
	if w.sendTyped && st == w.sendState && w.ownerUIDNow() == w.sendUID {
		return nil
	}
	if w.ocOwner == ownerSame {
		return fmt.Errorf("the owner of the OpenCode listener on port %d changed since it was chosen; no credential was sent; nothing was written", w.ocPort)
	}
	if w.urlExplicit && !w.o.yes && w.d.isTTY {
		who := "is owned by another user"
		if st != ownerForeign {
			who = "answers but its owner could not be verified"
		}
		return w.confirmTyped(st, who)
	}
	return w.credentialOwnerCheck()
}

// ownerUIDNow is the uid that owns the chosen listener right now (-1 when it cannot be read).
func (w *wizard) ownerUIDNow() int {
	if w.ocPort == 0 || w.d.listenUID == nil {
		return -1
	}
	return w.d.listenUID(w.ocPort)
}

// passwordFileSource names where the password file came from, for the messages: the flag or the environment.
func (w *wizard) passwordFileSource() string {
	if w.o.opencodePwFile != "" {
		return "--opencode-password-file"
	}
	return "OPENCODE_SERVER_PASSWORD_FILE"
}

// procNetListenUID is the uid that owns the LISTEN socket(s) on port in the text of /proc/net/tcp (or tcp6),
// loopback or wildcard: -1 when nothing listens there, -2 when several uids do or a uid column is unreadable.
func procNetListenUID(text string, port int) int {
	uid := -1
	for i, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 || f[3] != "0A" {
			continue
		}
		addr, p, ok := strings.Cut(f[1], ":")
		if !ok {
			continue
		}
		if n, err := strconv.ParseUint(p, 16, 32); err != nil || int(n) != port {
			continue
		}
		switch addr {
		case "0100007F", "00000000", "00000000000000000000000001000000", "00000000000000000000000000000000", "0000000000000000FFFF00000100007F":
		default:
			continue
		}
		u, err := strconv.Atoi(f[7])
		switch {
		case err != nil:
			return -2
		case uid == -1:
			uid = u
		case uid != u:
			return -2
		}
	}
	return uid
}

// productionListenUID reads the owning uid of a loopback port from /proc/net/tcp and tcp6 (-1 without /proc).
func productionListenUID() func(port int) int {
	return func(port int) int {
		uid := -1
		for _, f := range []string{"tcp", "tcp6"} {
			data, err := readCapped(filepath.Join("/proc", "net", f), procNetCap)
			if err != nil {
				continue
			}
			switch u := procNetListenUID(string(data), port); {
			case u == -1:
			case uid == -1:
				uid = u
			case uid != u:
				return -2
			}
		}
		return uid
	}
}
