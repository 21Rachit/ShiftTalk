package inbox

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeIG is a tiny stand-in for instagram.com, for driving the real
// FirefoxInbox in real Firefox. Like the real site, its inbox page loads the
// chats through a GraphQL query (alongside other queries), and its chat pages
// have a contenteditable message box where Enter sends. It only models what
// FirefoxInbox relies on; the real site is covered by the manual smoke test.
type fakeIG struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	threads []*fakeThread
	nextID  int
	ts      int64

	mode      string // "", "checkpoint" or "loggedout"
	dropSends bool   // sends reach the site but never appear in the chat
	draft     string // text Instagram left in the message box (an unsent draft)
	noBox     bool   // chat pages have no message box
	queryName string // what the inbox page calls its query (default: the real name)
	sends     []fakeSend
}

const (
	viewerFbid = "17800000000000100"
	peerFbid   = "17800000000000201"
)

type fakeThread struct {
	key, peer string
	msgs      []map[string]any // newest first, like Instagram
}

type fakeSend struct {
	Thread string `json:"thread"`
	Text   string `json:"text"`
	Inputs int    `json:"inputs"` // input events: one per typed character
}

func newFakeIG(t *testing.T) *fakeIG {
	f := &fakeIG{t: t, ts: 1734500000000, queryName: inboxQuery}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /direct/inbox/", f.page(inboxPage))
	mux.HandleFunc("GET /direct/t/{key}/", f.page(chatPage))
	mux.HandleFunc("GET /challenge/", f.plain("Help us confirm it's you"))
	mux.HandleFunc("GET /accounts/login/", f.plain("Log in to Instagram"))
	mux.HandleFunc("POST /api/graphql", f.graphql)
	mux.HandleFunc("POST /fake/send", f.send)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// contact adds an inbound message, creating the chat if needed.
func (f *fakeIG) contact(key, peer, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	th := f.thread(key)
	if th == nil {
		th = &fakeThread{key: key, peer: peer}
		f.threads = append(f.threads, th)
	}
	f.addMsg(th, peerFbid, text)
}

func (f *fakeIG) addMsg(th *fakeThread, sender, text string) {
	f.nextID++
	f.ts += 1000
	m := map[string]any{"id": fmt.Sprintf("mid.$%d", f.nextID), "sender_fbid": sender,
		"timestamp_ms": fmt.Sprint(f.ts), "content_type": "TEXT", "text_body": text}
	th.msgs = append([]map[string]any{m}, th.msgs...)
}

func (f *fakeIG) thread(key string) *fakeThread {
	for _, th := range f.threads {
		if th.key == key {
			return th
		}
	}
	return nil
}

func (f *fakeIG) set(fn func(f *fakeIG)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeIG) sent() []fakeSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeSend(nil), f.sends...)
}

// The inbox page loads its data the way Instagram's does: form-encoded
// GraphQL POSTs named by fb_api_req_friendly_name.
var inboxPage = template.Must(template.New("inbox").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Inbox • Direct</title></head><body>
<nav>Chats</nav>
<script>
for (const name of ["IGDBadgeCountOffMsysQuery", {{.Query}}, "IGDThreadDetailQuery"]) {
  fetch("/api/graphql", {method: "POST", headers: {"Content-Type": "application/x-www-form-urlencoded"},
    body: new URLSearchParams({fb_api_req_friendly_name: name, variables: "{}", doc_id: "1"})});
}
</script></body></html>`))

var chatPage = template.Must(template.New("chat").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>Chat • Direct</title></head><body>
{{if .Box}}<div role="textbox" contenteditable="true" id="box">{{.Draft}}</div>{{end}}
<script>
const thread = {{.Thread}};
const box = document.getElementById("box");
let inputs = 0;
if (box) {
  box.addEventListener("input", () => { inputs++; });
  box.addEventListener("keydown", (e) => {
    if (e.key !== "Enter" || e.shiftKey) return;
    e.preventDefault();
    const text = box.innerText;
    fetch("/fake/send", {method: "POST", body: JSON.stringify({thread, text, inputs})});
    box.innerHTML = "";
    inputs = 0;
  });
}
</script></body></html>`))

func (f *fakeIG) page(tmpl *template.Template) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		mode, draft, box, query := f.mode, f.draft, !f.noBox, f.queryName
		f.mu.Unlock()
		switch mode {
		case "checkpoint":
			http.Redirect(w, r, "/challenge/?next="+r.URL.Path, http.StatusFound)
			return
		case "loggedout":
			http.Redirect(w, r, "/accounts/login/?next="+r.URL.Path, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		tmpl.Execute(w, map[string]any{"Thread": r.PathValue("key"), "Draft": draft, "Box": box, "Query": query})
	}
}

func (f *fakeIG) plain(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!DOCTYPE html><html><body><h1>%s</h1></body></html>", text)
	}
}

func (f *fakeIG) graphql(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.PostForm.Get("fb_api_req_friendly_name") != f.queryName {
		writeJSON(w, 200, map[string]any{"data": map[string]any{"other": true}})
		return
	}
	edges := []map[string]any{}
	for _, th := range f.threads {
		msgs := []map[string]any{}
		for i, m := range th.msgs {
			if i == 5 { // Instagram sends the last 5 per chat
				break
			}
			msgs = append(msgs, map[string]any{"node": m})
		}
		edges = append(edges, map[string]any{"node": map[string]any{"as_ig_direct_thread": map[string]any{
			"thread_key": th.key, "thread_title": th.peer, "is_group": false,
			"viewer":         map[string]any{"id": "100", "interop_messaging_user_fbid": viewerFbid},
			"users":          []map[string]any{{"id": "201", "username": th.peer, "interop_messaging_user_fbid": peerFbid}},
			"slide_messages": map[string]any{"edges": msgs},
		}}})
	}
	writeJSON(w, 200, map[string]any{"data": map[string]any{"get_slide_mailbox_for_iris_subscription": map[string]any{
		"threads_by_folder": map[string]any{"edges": edges},
	}}})
}

func (f *fakeIG) send(w http.ResponseWriter, r *http.Request) {
	var s fakeSend
	if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, s)
	if th := f.thread(s.Thread); th != nil && !f.dropSends {
		f.addMsg(th, viewerFbid, strings.TrimRight(s.Text, "\n"))
	}
	w.WriteHeader(204)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
