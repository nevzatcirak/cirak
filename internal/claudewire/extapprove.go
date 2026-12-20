package claudewire

// D85 item 4 (amends D81 item 1): the console approves the observed extension set of a worker. This file is the one place that decides what the console shows
// and what an approval writes; it uses the same store and the same Save as `cirak claude extensions approve`. Names only, never a path, a URL or a value.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// The closed states of one row of the extension view.
const (
	ExtApproved = "approved" // in the approved set and observed
	ExtNew      = "new"      // observed, not approved: the action approves it
	ExtDenied   = "denied"   // a denied connector: listed, never approvable
	ExtRemoved  = "removed"  // approved but no longer observed: the action drops it
	ExtBuiltin  = "builtin"  // a plugin every start reports (claudecode.BuiltinBaseline): needs no approval, is never new or removed, and is kept when an approval writes the observed names
)

// Closed refusals of the approval. Each is a word the audit line and the page may show.
var (
	ErrExtOff       = errors.New("account_extensions_off")
	ErrExtNothing   = errors.New("no_observed_set")
	ErrExtUnchanged = errors.New("nothing_to_approve")
	ErrExtStale     = errors.New("stale")
	ErrExtBadWorker = errors.New("bad_worker")
)

// ExtensionRow is one name of the view.
type ExtensionRow struct {
	Kind  string // "plugin" or "mcp"
	Name  string
	State string // one of the Ext* states
}

// ExtensionView is what the console page shows for one worker.
type ExtensionView struct {
	Worker       string
	Account      bool // harness.claude.worker_account_extensions
	Found, Seen  bool // an approved file exists; an observed file exists
	Rows         []ExtensionRow
	Digest       string // 64 hex over exactly the approved and observed names the view was built from
	Approvable   bool   // the action would be accepted now
	New, Removed int
}

// ExtensionView reads both files and classifies every name. It fails only when a store file is unusable.
func (st ExtensionStore) ExtensionView(worker string, account bool, deny []string) (ExtensionView, error) {
	v, _, err := st.build(worker, account, deny)
	return v, err
}

// build returns the view plus the exact set an approval would write (observed minus denied). A name outside the closed character set never gets here: Load refuses the file.
func (st ExtensionStore) build(worker string, account bool, deny []string) (ExtensionView, claudecode.ExtensionSet, error) {
	v := ExtensionView{Worker: worker, Account: account}
	if !claudecode.ValidWorkerName(worker) {
		return v, claudecode.ExtensionSet{}, ErrExtBadWorker
	}
	approved, found, err := st.Load(worker, false)
	if err != nil {
		return v, claudecode.ExtensionSet{}, err
	}
	observed, seen, err := st.Load(worker, true)
	if err != nil {
		return v, claudecode.ExtensionSet{}, err
	}
	v.Found, v.Seen = found, seen
	pol := claudecode.ExtensionPolicy{Account: true, Deny: deny}
	has := func(l []string, n string) bool {
		for _, x := range l {
			if x == n {
				return true
			}
		}
		return false
	}
	want := claudecode.ExtensionSet{Version: 1, Plugins: []string{}, MCP: []string{}}
	add := func(kind string, obs, app []string) {
		for _, n := range obs {
			row := ExtensionRow{Kind: kind, Name: n}
			switch {
			case kind == "plugin" && isBuiltinPlugin(n):
				row.State = ExtBuiltin
			case kind == "mcp" && pol.IsDenied(n):
				row.State = ExtDenied
			case has(app, n):
				row.State = ExtApproved
			default:
				row.State = ExtNew
				v.New++
			}
			if row.State == ExtApproved || row.State == ExtNew || row.State == ExtBuiltin {
				if kind == "plugin" {
					want.Plugins = append(want.Plugins, n)
				} else {
					want.MCP = append(want.MCP, n)
				}
			}
			v.Rows = append(v.Rows, row)
		}
		for _, n := range app {
			if !has(obs, n) && !(kind == "plugin" && isBuiltinPlugin(n)) {
				v.Rows = append(v.Rows, ExtensionRow{Kind: kind, Name: n, State: ExtRemoved})
				v.Removed++
			}
		}
	}
	add("plugin", observed.Plugins, approved.Plugins)
	add("mcp", observed.MCP, approved.MCP)
	v.Digest = extensionDigest(approved, observed, account, deny)
	v.Approvable = account && seen && v.New+v.Removed > 0
	return v, want.Normalized(), nil
}

// extensionDigest binds an approval to what the human saw: the approved and the observed names, one name per line under a count header, so that no two different pairs of sets
// hash alike.
func extensionDigest(approved, observed claudecode.ExtensionSet, account bool, deny []string) string {
	h := sha256.New()
	put := func(tag string, l []string) {
		h.Write([]byte(tag + ":" + strconv.Itoa(len(l)) + "\n"))
		for _, n := range l {
			h.Write([]byte(n + "\n")) // a name never holds a newline (the closed character set), so the line is the boundary
		}
	}
	h.Write([]byte("cirak-ext-approve-v2\n"))
	// F2 of the review of #1349: what the page showed as denied, and whether the opt-in was on, are part of what was approved. The deny list is compared the way
	// IsDenied compares it (lower case), once per entry, in a fixed order.
	if account {
		h.Write([]byte("account:on\n"))
	} else {
		h.Write([]byte("account:off\n"))
	}
	low := make([]string, 0, len(deny))
	for _, d := range deny {
		low = append(low, strings.ToLower(d))
	}
	put("deny", uniqSorted(low))
	put("approved-plugins", approved.Normalized().Plugins)
	put("approved-mcp", approved.Normalized().MCP)
	put("observed-plugins", observed.Normalized().Plugins)
	put("observed-mcp", observed.Normalized().MCP)
	return hex.EncodeToString(h.Sum(nil))
}

// ApproveObserved re-reads both files and writes the observed set (denied connectors excluded) as the approved set, but only when digest is the digest of what it
// reads now: a file that changed since the page loaded is ErrExtStale and nothing is written. The returned view is the one that was approved.
func (st ExtensionStore) ApproveObserved(worker string, account bool, deny []string, digest string) (ExtensionView, error) {
	v, want, err := st.build(worker, account, deny)
	if err != nil {
		return v, err
	}
	switch {
	case !account:
		return v, ErrExtOff
	case !v.Seen:
		return v, ErrExtNothing
	case digest != v.Digest:
		return v, ErrExtStale
	case v.New+v.Removed == 0:
		return v, ErrExtUnchanged
	}
	if err := st.Save(worker, false, want); err != nil {
		return v, err
	}
	return v, nil
}

// uniqSorted returns the list sorted and without repeats (a copy).
func uniqSorted(l []string) []string {
	c := append([]string{}, l...)
	sort.Strings(c)
	out := c[:0]
	for _, n := range c {
		if len(out) == 0 || out[len(out)-1] != n {
			out = append(out, n)
		}
	}
	return out
}

// isBuiltinPlugin reports whether name is one of the builtin plugins every start of the pinned CLI reports (claudecode.BuiltinBaseline).
func isBuiltinPlugin(name string) bool {
	for _, b := range claudecode.BuiltinBaseline {
		if name == b {
			return true
		}
	}
	return false
}
