package dashboard

import (
	"strings"
	"testing"
	"time"
)

// AGENT-PAGE item 4 (task #2720, D212): the kind of work beside the name wherever an agent is listed: Home, a project, History (G-Project: "Kindi Security"). In English, as the
// craft's gloss is (lang="en" on a Turkish page); a name that is not a craft's has none.

const kindSecurity = `<span class="akind" lang="en">Security</span>`

func TestTheKindOfWorkIsBesideTheNameOnAProjectAndOnHome(t *testing.T) {
	m := s4Agents()
	p := fit2Get(t, NullSource{}, m, Options{}, "/projects/login-keycloak")
	wantAll(t, "the project page", p, `<span class="sname">Kindi</span>`+kindSecurity, `<span class="sname">Shannon</span><span class="akind" lang="en">Data and networks</span>`)
	if strings.Contains(p, `<span class="label">Data and networks</span>`) || strings.Contains(p, `<span class="label">data and networks</span>`) {
		t.Error("the kind is said twice: beside the name and as the line under it")
	}
	h := s4Home(t, &fakeSource{}, &m, Options{})
	wantAll(t, "Home", h, `<span class="hrow-name">Kindi</span>`+kindSecurity)
	m.Rows[0].Workspaces[0].Agents = append(m.Rows[0].Workspaces[0].Agents, ProjectAgentRow{Name: "atlas", Directory: "/work/atlas", Running: true, LastRun: v2Now})
	// PROJECT-PAGE (#2722, G-Project): a name that is not a craft's has its letter and the page's own word "Agent", not an English gloss
	if p := fit2Get(t, NullSource{}, m, Options{}, "/projects/login-keycloak"); !strings.Contains(p, `<span class="sname">Atlas</span><span class="akind">Agent</span>`) {
		t.Error("a name that is not a craft's has no kind \"Agent\"")
	}
}

func TestTheKindOfWorkIsBesideTheNameInHistory(t *testing.T) {
	for _, lang := range []string{"en", "tr"} {
		b := histGetLang(t, &fakeHistory{read: histEntries()}, histRows, "/history", lang)
		wantAll(t, "History "+lang, b, `<span class="sname">Kindi</span>`+kindSecurity)
	}
	_ = time.Second
}
