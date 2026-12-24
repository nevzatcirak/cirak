package dashboard

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// ADR-038 A4 CN6 (D100, D107): the OpenCode provider rows of the Connections part of a profile page. One row per provider named in the profile's OpenCode body: the secret its
// `apiKey` refers to and whether the profile holds it. The page READS the canonical body (references to secrets, never a value) and the secrets' metadata; nothing here can carry
// a value, and the one place a key is typed is the existing secret form (Set the key) or the Add a provider form of dashboard-connections.js.

// maxProviderRows bounds the rows of a page; more are counted, not listed.
const maxProviderRows = 16

// providerKeyRe is the shape of the secret name of a key reference (the store's name rule) and providerIDRe the provider ids of the body's closed schema (internal/ocrender).
var providerKeyRe = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
var providerIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// provRow is one provider of the body.
type provRow struct {
	ID, Label    string
	Ref          string // the secret the body refers to; "" when it refers to none
	State, Class string // key set, key missing, refused, no key
	Until, Say   string
	Missing      bool // draw Set the key
}

// providerVendors is the static table of the Add a provider list: the id of each closed choice, its label and the page where that vendor makes a key. It is text of this page's
// source, never fetched and never a link (the profile page carries no external address, profiles_test.go). UNVERIFIED: the addresses were written from the vendors' own sites as
// known to the author and not opened by the build.
var providerVendors = []struct{ ID, Label, KeyPage string }{
	{"anthropic", "Anthropic", "console.anthropic.com/settings/keys"},
	{"openai", "OpenAI", "platform.openai.com/api-keys"},
	{"openrouter", "OpenRouter", "openrouter.ai/keys"},
	{"google", "Google", "aistudio.google.com/apikey"},
}

// providerSentences says, per state, what the person sees and does. The reference is named in the row, so the sentence does not carry it.
var providerSentences = map[string]string{
	"key set":     "The profile holds this key. It is never shown again; to change it, set it again in the Secrets card.",
	"key missing": "The body refers to a key this profile does not hold, so a new workspace of this profile cannot start OpenCode with it. Set the key.",
	"refused":     "The body refers to a secret that holds a harness login, which a provider key may not be. Edit the body above.",
	"no key":      "The body gives this provider no key reference.",
}

// providerBody is the part of the canonical body the rows read; anything else is ignored (the store validated the body and the rows are only a view of it).
type providerBody struct {
	Provider map[string]struct {
		Name    string `json:"name"`
		Options struct {
			APIKey json.RawMessage `json:"apiKey"`
		} `json:"options"`
	} `json:"provider"`
}

// providerRows reads the rows of one profile. A body that cannot be read gives no rows (the second value says so, so the page can say it).
func providerRows(p ProfileRow, now time.Time) (rows []provRow, more int, unreadable bool) {
	if p.OpenCode == "" {
		return nil, 0, false
	}
	var b providerBody
	if json.Unmarshal([]byte(p.OpenCode), &b) != nil {
		return nil, 0, true
	}
	held := map[string]ProfileSecretRow{}
	for i, s := range p.Secrets {
		if i < maxProfileSecret {
			held[s.Name] = s
		}
	}
	ids := make([]string, 0, len(b.Provider))
	for id := range b.Provider {
		if providerIDRe.MatchString(id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if len(rows) >= maxProviderRows {
			more = len(ids) - len(rows)
			break
		}
		pv := b.Provider[id]
		r := provRow{ID: id, Label: id}
		if pv.Name != "" && len(pv.Name) <= 64 {
			r.Label = pv.Name
		}
		var ref struct {
			Secret string `json:"secret"`
		}
		if len(pv.Options.APIKey) > 0 && json.Unmarshal(pv.Options.APIKey, &ref) == nil && providerKeyRe.MatchString(ref.Secret) {
			r.Ref = ref.Secret
		}
		switch s, ok := held[r.Ref]; {
		case r.Ref == "":
			r.State, r.Class = "no key", "chip"
		case ocReservedRefs[r.Ref]:
			r.State, r.Class = "refused", "chip chip--error"
		case ok:
			r.State, r.Class = "key set", "chip chip--ok"
			t, cls := expiryText(now, s.Expires)
			if cls != "" {
				r.Class = cls
			}
			r.Until = "set " + s.SetAt.UTC().Format("2006-01-02") + ", expires: " + t
		default:
			r.State, r.Class, r.Missing = "key missing", "chip chip--warn", true
		}
		r.Say = providerSentences[r.State]
		rows = append(rows, r)
	}
	return rows, more, false
}

func providerMoreText(n int) string { return "and " + strconv.Itoa(n) + " more providers" }
