package dashboard

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// LANG-2b (task #2711, D206, D209): Projects, a project and an agent in both languages, and the merge rows that Home and an agent's Changes tab share (E's P2-2 of #2701: "{0} göster"
// held an English "3 files"; the title of a request without one was English). The English pages stay as they were: the tests of CONSOLE-S3, S3b, S4, FIT-2..10 hold them.

func turkishGet(t *testing.T, h http.Handler, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set(langHeader, "tr")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s (tr) = %d", target, w.Code)
	}
	return w.Body.String()
}

var mainLangEN = regexp.MustCompile(`<main id="content"[^>]* lang="en"`)

func wantAll(t *testing.T, what, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s has not %q", what, w)
		}
	}
}

func wantNone(t *testing.T, what, body string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(body, b) {
			t.Errorf("%s says %q", what, b)
		}
	}
}

func projectsTR(t *testing.T, m ProjectPagesModel, target string) string {
	t.Helper()
	return turkishGet(t, NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }}), target)
}

func TestProjectsListInTurkish(t *testing.T) {
	b := projectsTR(t, s3Model(), "/projects")
	if mainLangEN.MatchString(b) {
		t.Error("the converted Projects list still says its words are English")
	}
	wantAll(t, "the Turkish Projects list", b, "<title>Projeler - Cirak</title>", `<h1 id="h-main">Projeler</h1>`, "2 çalışma alanı, 3 ajan", "Henüz çalışma alanı yok")
	wantNone(t, "the Turkish Projects list", b, ">Projects<", "workspaces", "No workspace yet")
	m := s3Model()
	m.Rows[1].State = "clone_failed"
	if b := projectsTR(t, m, "/projects"); !strings.Contains(b, "Klonlama başarısız oldu · ") {
		t.Error("a project's state is not Turkish")
	}
	empty := projectsTR(t, ProjectPagesModel{}, "/projects")
	wantAll(t, "the empty Turkish Projects list", empty, "<h2>Henüz proje yok.</h2>", "Sınırlarını burada ayarlamak için bir proje kaydedin.")
}

func TestAProjectInTurkish(t *testing.T) {
	m := s3Model()
	m.Rows[0].Workspaces[1].IdleStopMinutes = 120
	b := projectsTR(t, m, "/projects/api")
	if mainLangEN.MatchString(b) {
		t.Error("the converted project page still says its words are English")
	}
	wantAll(t, "the Turkish project page", b, "2 çalışma alanı, 3 ajan", `<span class="sval">Çalışıyor</span>`, `<span class="sval">Henüz çalışmadı</span>`, `aria-label="login-keycloak ajanları"`,
		"2 saat iş olmadığı için durduruldu. Hiçbir şey kaybolmadı.", `<span class="sname">Sınırlar</span><span class="sval">4 GB, 2 çekirdek</span>`, `<span class="sname">Bellek</span><span class="sval">4 GB / 8 GB`,
		"· bu proje için ayarlandı", "· şablondan", "en çok 12288 MiB olabilir (workspace.host_memory_mib)", "<legend>Sınırları değiştirin</legend>", "Sınırları kaydet", "Bu projenin her çalışma alanının sınırları")
	wantNone(t, "the Turkish project page", b, ">Working<", ">Idle<", "Nothing is lost", "Change the limits", " of 8 GB", "workspaces,")
	m.Rows[0].Workspaces[1].IdleStopMinutes = 0
	wantAll(t, "the Turkish stopped workspace", projectsTR(t, m, "/projects/api"), "Hiçbir şey kaybolmadı; bir ajandan içinde çalışması istendiğinde yeniden başlar.")
}

func TestAnAgentAndItsChangesTabInTurkish(t *testing.T) {
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true}}}}
	o := Options{Workspaces: ws, Projects: fakeProjectPages{m: fit3Model(fit3Ask("pending"))}, Now: func() time.Time { return v2Now }}
	h := NewHandlerOptions(fit2Source(fit2Model()), nil, o)
	did := turkishGet(t, h, "/projects/login-keycloak/main/kindi")
	if mainLangEN.MatchString(did) {
		t.Error("the converted agent page still says its words are English")
	}
	wantAll(t, "the Turkish agent page", did, `<p class="back"><a href="/projects/login-keycloak">login-keycloak</a></p>`, ">Ne yaptı, ", " adım<", `<span class="sname">Değişiklikler</span><span class="sval">`, " dosya</span></a>", "6 dosya okudu", "refusal.go değiştirdi", "çalıştırdı")
	wantAll(t, "the Turkish agent page's buttons", did, `>Çalışma alanını durdur</button>`, `hidden>Yine de durdur</button>`)
	wantNone(t, "the Turkish agent page", did, "Back to home", "What it did", "Read 6 files", "Changed ", ">Stop<", "Stop anyway")
	tab := turkishGet(t, h, "/projects/login-keycloak/main/kindi?tab=changes")
	wantAll(t, "the Turkish Changes tab", tab, "Kindi, ", " değiştirdi</h1>", `aria-label="Değişen dosyalar"`, `<p class="agent-acts-line">Tüm denetimler geçti</p>`, `hidden>Birleştir</button>`, `hidden>Reddet</button>`,
		"<summary>Cirak neleri denetler</summary>", "Cirak&#39;ın okuyabildiği tüm denetimler geçti.", "Commit <code>0123456</code>")
	wantNone(t, "the Turkish Changes tab", tab, "What Cirak checks", ">Decline<", ">Merge<", "All checks passed", "All the checks")
}

func TestTheLinesOfAFileInTurkish(t *testing.T) {
	ask := fit3Ask("pending")
	lp := linesRig(ask)
	lp.ans.Patch = "@@ -12,3 +12,7 @@ func main() {\n addr := cfg.Listen\n+x\n@@ -40,2 +44,3 @@\n context\n+more\n"
	lp.ans.Head = "fedcba9876543210fedcba9876543210fedcba98"
	b := turkishGet(t, NewHandlerOptions(fit2Source(fit2Model()), nil, Options{Projects: lp, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/kindi/changes/0")
	wantAll(t, "the Turkish lines", b, "12. satırdan itibaren değişiklikler, func main() { içinde", "44. satırdan itibaren değişiklikler<", `aria-label="internal/refusal.go dosyasının değişen satırları"`,
		"Gönderildiği hâliyle, commit <code>fedcba9</code>; Birleştir&#39;in getirdiği commit değil")
	wantNone(t, "the Turkish lines", b, "Changes from line", "As pushed")
	lp.ans = ChangedLinesAnswer{Word: "lines_moved"}
	if b := turkishGet(t, NewHandlerOptions(fit2Source(fit2Model()), nil, Options{Projects: lp, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/kindi/changes/0"); !strings.Contains(b, "İstek yapıldıktan sonra dal ilerledi") {
		t.Error("the reader's word is not said in Turkish")
	}
}

func TestHomesMergeRowInTurkish(t *testing.T) {
	m := pubModel()
	m.Merges = []ProjectMergeAsk{askAt("pending", "")}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }})
	b := turkishGet(t, h, "/")
	wantAll(t, "the Turkish merge row", b, `<h2 class="need-title">Pull request #7</h2>`, "Tüm denetimler geçti. Pull request, api içinde 3 dosya değiştiriyor.", ">3 dosya göster</a>",
		"<summary>Cirak neleri denetler</summary>", `hidden>Reddet</button>`)
	wantNone(t, "the Turkish merge row", b, "3 files", "What Cirak checks", ">Decline<", "All checks passed")
}

func TestTheMergeSentencesSayACountInsideASentence(t *testing.T) {
	a := askAt("pending", "x")
	a.Files = 0
	if v := askViewIn("en", a, v2Now); v.FilesText != "No files" || v.Short != "All checks passed. The pull request changes no files in api." {
		t.Errorf("no file, English: %q / %q", v.FilesText, v.Short)
	}
	a.Files = 1
	if v := askViewIn("tr", a, v2Now); v.FilesText != "1 dosya" || v.State != "Sizi bekliyor" || v.Lang != "tr" {
		t.Errorf("one file, Turkish: %+v", v)
	}
	if v := askView(a, v2Now); v.Lang != "en" || v.Short != "All checks passed. The pull request changes 1 file in api." {
		t.Errorf("the Publishing card's request is not English: %+v", v)
	}
}

func TestNotInAProjectInTurkish(t *testing.T) {
	src := &fakeSource{rows: []Session{{Harness: "claudecode", ID: "s1", Title: "t", Root: "/srv/clones/scratch", LifecycleRoot: "/srv/clones/scratch", State: "idle"}}}
	ws := &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "notes", Record: "stopped"}}}}
	b := turkishGet(t, NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: projectModel()}, Workspaces: ws}), "/projects")
	wantAll(t, "the Turkish rest of the list", b, "<summary>Bir projede olmayanlar</summary>", `<h2 id="h-notyet">Henüz proje olmayanlar</h2>`, `<span class="sname">scratch</span><span class="sval">1 oturum</span>`,
		`<h2 id="h-noproject">Projesi olmayanlar</h2>`, `<span class="sname">notes</span><span class="sval">durduruldu</span>`, `<a href="/workspaces">Çalışma alanları</a>`)
	wantNone(t, "the Turkish rest of the list", b, "1 session", ">stopped<", "Not in a project")
}

func TestAStoppedAgentSaysWhyItShowsNothingInTurkish(t *testing.T) {
	m := fit3Model()
	m.Rows[0].Workspaces[0].State = "stopped"
	b := turkishGet(t, NewHandlerOptions(&fakeSource{}, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/popper")
	wantAll(t, "the Turkish stopped agent", b, "Burada henüz okunacak bir şey yok.", "Popper sonra ne yaparsa burada görünür.", `<p class="agent-state">Durduruldu. Son çalışma <time`)
}
