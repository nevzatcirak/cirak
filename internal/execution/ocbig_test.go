package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// OC-BIG (#3235): one USER message whose info.summary.diffs is 20 MiB sits between normal messages; the real client reads it, so the watching read, the admission read and the unfinished check all see
// the session. A real over-limit text is the plain error, and a walk that had to halve goes back to the larger size.

func bigUser(id string, files int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"info":{"id":%q,"role":"user","sessionID":"ses_big","time":{"created":5},"summary":{"diffs":[`, id)
	patch := strings.Repeat("p", 1<<20)
	for i := 0; i < files; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"file":"f%d","patch":"%s","additions":1,"deletions":0}`, i, patch)
	}
	b.WriteString(`]}},"parts":[]}`)
	return b.String()
}

func plainMsg(id, role, parent string, done bool) string {
	comp := ""
	if done {
		comp = `,"completed":9`
	}
	p := ""
	if parent != "" {
		p = `,"parentID":"` + parent + `"`
	}
	return fmt.Sprintf(`{"info":{"id":%q,"role":%q,"sessionID":"ses_big"%s,"time":{"created":2%s}},"parts":[]}`, id, role, p, comp)
}

// pagedNative serves GET /session/ses_big/message the way the installed API does (newest `limit` before the cursor, chronological inside the page).
func pagedNative(t *testing.T, all []string, reads *[]int) *opencode.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		*reads = append(*reads, lim)
		end := len(all)
		if before := r.URL.Query().Get("before"); before != "" {
			end = -1
			for i, m := range all {
				var h struct{ Info struct{ ID string } }
				_ = json.Unmarshal([]byte(m), &h)
				if h.Info.ID == before {
					end = i
				}
			}
		}
		start := max(end-lim, 0)
		if start > 0 {
			var h struct{ Info struct{ ID string } }
			_ = json.Unmarshal([]byte(all[start]), &h)
			w.Header().Set("X-Next-Cursor", h.Info.ID)
		}
		_, _ = io.WriteString(w, "["+strings.Join(all[start:end], ",")+"]")
	}))
	t.Cleanup(srv.Close)
	c, err := opencode.New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTheWatchingAndTheAdmissionReadsTakeASessionWithAHugeUserMessage(t *testing.T) {
	all := []string{plainMsg("msg_a1", "assistant", "", true), bigUser("msg_u2", 20), plainMsg("msg_a3", "assistant", "msg_u2", true), plainMsg("msg_u4", "user", "", false)}
	var reads []int
	c := pagedNative(t, all, &reads)
	got, err := readTurnHistory(context.Background(), pagerOnly{c}, "ses_big", "msg_u2")
	if err != nil || len(got) != 4 || got[1].Info.ID != "msg_u2" || got[1].Info.DiffState() != opencode.DiffChanges {
		t.Fatalf("the turn read: %d messages, %v", len(got), err)
	}
	hist, err := readAdmissionHistory(context.Background(), pagerOnly{c}, "ses_big")
	if err != nil || len(hist) != 4 {
		t.Fatalf("the admission read: %d messages, %v", len(hist), err)
	}
	if opencode.UnfinishedAssistant(hist) {
		t.Error("the session is taken for one with an unfinished message")
	}
}

type pagerOnly struct{ c *opencode.Client }

func (p pagerOnly) Get(context.Context, string) (opencode.Session, error) {
	return opencode.Session{}, nil
}
func (p pagerOnly) Permissions(context.Context) ([]opencode.Permission, error) { return nil, nil }
func (p pagerOnly) History(ctx context.Context, id string) ([]opencode.Message, error) {
	return p.c.History(ctx, id)
}
func (p pagerOnly) Status(context.Context) (map[string]opencode.Status, error) { return nil, nil }
func (p pagerOnly) Prompt(context.Context, string, string, string) error       { return nil }
func (p pagerOnly) Abort(context.Context, string) error                        { return nil }
func (p pagerOnly) HistoryPage(ctx context.Context, id string, limit int, before string) ([]opencode.Message, string, error) {
	return p.c.HistoryPage(ctx, id, limit, before)
}

func TestARealOverLimitMessageIsTheTooLargeErrorAndAHalvedWalkGoesBackToTheLargeSize(t *testing.T) {
	huge := `{"info":{"id":"msg_h","role":"assistant","sessionID":"ses_big","time":{"created":2,"completed":3}},"parts":[{"type":"text","text":"` + strings.Repeat("z", 9<<20) + `"}]}`
	var reads []int
	all := []string{plainMsg("msg_u1", "user", "", false), huge}
	c := pagedNative(t, all, &reads)
	if _, err := readAdmissionHistory(context.Background(), pagerOnly{c}, "ses_big"); !errIsTooLarge(err) {
		t.Fatalf("a real over-limit message: %v", err)
	}
	if n := len(reads); n < 2 || reads[0] != probeHistoryPage || reads[len(reads)-1] != 1 {
		t.Errorf("the page sizes read: %v (halving down to one message)", reads)
	}
	// two big messages side by side in a long walk: the page that holds both does not fit, the walk halves, and after them it reads the larger size again
	reads = nil
	six := func(id string) string {
		return `{"info":{"id":"` + id + `","role":"assistant","sessionID":"ses_big","parentID":"msg_user","time":{"created":2,"completed":3}},"parts":[{"type":"text","text":"` + strings.Repeat("z", 6<<20) + `"}]}`
	}
	long := []string{plainMsg("msg_user", "user", "", false)}
	for i := 0; i < 130; i++ {
		switch i {
		case 60:
			long = append(long, six("msg_l_h1"))
		case 61:
			long = append(long, six("msg_l_h2"))
		default:
			long = append(long, plainMsg("msg_l"+strconv.Itoa(100000+i), "assistant", "msg_user", true))
		}
	}
	c = pagedNative(t, long, &reads)
	got, err := readTurnHistory(context.Background(), pagerOnly{c}, "ses_big", "msg_user")
	if err != nil || len(got) != 131 {
		t.Fatalf("%d messages, %v", len(got), err)
	}
	larger := 0
	for i := 1; i < len(reads); i++ {
		if reads[i] == probeHistoryPage && reads[i-1] < probeHistoryPage {
			larger++
		}
	}
	if larger == 0 {
		t.Errorf("after a halved page the walk never went back to the larger size: %v", reads)
	}
}

func errIsTooLarge(err error) bool { return err != nil && strings.Contains(err.Error(), "8 MiB") }

// OC-BIG-2 (#3247, B's F8): the admission read goes back to the larger page size after a halved page, as the turn read does.
func TestTheAdmissionReadGoesBackToTheLargeSizeAfterAHalvedPage(t *testing.T) {
	six := func(id string) string {
		return `{"info":{"id":"` + id + `","role":"assistant","sessionID":"ses_big","parentID":"msg_user","time":{"created":2,"completed":3}},"parts":[{"type":"text","text":"` + strings.Repeat("z", 6<<20) + `"}]}`
	}
	var all []string
	for i := 0; i < 120; i++ {
		switch i {
		case 40:
			all = append(all, six("msg_l_h1"))
		case 41:
			all = append(all, six("msg_l_h2"))
		default:
			all = append(all, plainMsg("msg_l"+strconv.Itoa(100000+i), "assistant", "msg_user", true))
		}
	}
	var reads []int
	c := pagedNative(t, all, &reads)
	if _, err := readAdmissionHistory(context.Background(), pagerOnly{c}, "ses_big"); err != nil {
		t.Fatal(err)
	}
	back := 0
	for i := 1; i < len(reads); i++ {
		if reads[i] == probeHistoryPage && reads[i-1] < probeHistoryPage {
			back++
		}
	}
	if back == 0 {
		t.Errorf("after a halved page the admission read never went back to the larger size: %v", reads)
	}
}
