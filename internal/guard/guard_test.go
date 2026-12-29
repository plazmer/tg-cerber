package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tg_block/internal/config"
	"tg_block/internal/store"
	"tg_block/internal/telegram"
)

type fakeAPI struct {
	mu    sync.Mutex
	calls []M
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p M
	json.NewDecoder(r.Body).Decode(&p)
	method := strings.TrimPrefix(r.URL.Path, "/")
	p["method"] = method
	f.calls = append(f.calls, p)
	var result any = true
	switch method {
	case "getChatMemberCount":
		result = 500
	case "getChatMember":
		result = M{"status": "member", "user": M{"id": p["user_id"]}}
		if p["user_id"] == float64(1) || p["user_id"] == float64(44) {
			result = M{"status": "administrator", "can_restrict_members": true, "can_delete_messages": true}
		}
	case "sendMessage", "copyMessage":
		result = M{"message_id": 1000 + len(f.calls)}
	case "getWebhookInfo":
		result = M{}
	}
	json.NewEncoder(w).Encode(M{"ok": true, "result": result})
}
func (f *fakeAPI) matching(method string) []M {
	f.mu.Lock()
	defer f.mu.Unlock()
	var a []M
	for _, p := range f.calls {
		if p["method"] == method {
			a = append(a, p)
		}
	}
	return a
}
func fixture(t *testing.T) (*Guard, *fakeAPI) {
	g, f := unbound(t)
	g.exec("INSERT INTO groups(gid,title) VALUES(-100,'Test')")
	return g.attach(-100, "Test", "", "off"), f
}
func unbound(t *testing.T) (*Guard, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	repo, err := store.NewSQLiteRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	g, err := New(config.Config{OwnerID: 9}, repo.DB(), telegram.NewClientWithEndpoint(srv.URL, nil), &telegram.User{ID: 1, Username: "testbot"}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	return g, api
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestModerationAndRecovery(t *testing.T) {
	g, f := fixture(t)
	ctx := context.Background()
	u := telegram.User{ID: 7, FirstName: "Ivan"}
	must(t, g.group(ctx, u, nil))
	if len(f.matching("restrictChatMember")) != 0 {
		t.Fatal("not off")
	}
	g.mode = "monitor"
	must(t, g.group(ctx, u, nil))
	if len(f.matching("restrictChatMember")) != 0 {
		t.Fatal("monitor mutated permissions")
	}
	g.mode = "on"
	must(t, g.group(ctx, telegram.User{ID: 44}, nil))
	if len(f.matching("restrictChatMember")) != 0 {
		t.Fatal("admin muted")
	}
	for i := int64(1); i <= 5; i++ {
		m := &telegram.Message{From: &u, MessageID: i, Thread: 10 + i, Text: "text"}
		must(t, g.group(ctx, u, m))
	}
	if n := len(f.matching("deleteMessage")); n != 5 {
		t.Fatalf("deleted %d", n)
	}
	must(t, g.decide(ctx, 7, "trusted", 1))
	must(t, g.decide(ctx, 7, "blocked", 1))
	must(t, g.group(ctx, u, nil))
	g.Tick(ctx)
	calls := f.matching("copyMessage")
	if len(calls) != 10 {
		t.Fatalf("copies %d", len(calls))
	}
	for i, p := range calls[5:] {
		if p["message_thread_id"] != float64(11+i) || p["chat_id"] != float64(-100) {
			t.Fatal(p)
		}
	}
	var state string
	must(t, g.db.QueryRow("SELECT state FROM members WHERE uid=7").Scan(&state))
	if state != "trusted" || g.started(7) {
		t.Fatal(state)
	}
	must(t, g.decide(ctx, 7, "blocked", 0))
	n := len(f.matching("restrictChatMember"))
	must(t, g.group(ctx, u, nil))
	if len(f.matching("restrictChatMember")) != n+1 {
		t.Fatal("block lost on rejoin")
	}
}
func TestSyncAndReply(t *testing.T) {
	g, f := fixture(t)
	ctx := context.Background()
	u := telegram.User{ID: 77}
	must(t, g.private(ctx, &telegram.Message{From: &u, Text: "/start"}))
	nonce := time.Now().UnixNano()
	g.exec("INSERT INTO candidates(gid,id,nonce) VALUES(-100,77,?),(-100,88,?)", nonce, nonce)
	g.exec("INSERT INTO people(id) VALUES(88); INSERT INTO members(gid,uid,state) VALUES(-100,88,'pending')")
	must(t, g.confirm(ctx, nonce))
	must(t, g.command(ctx, []string{"on"}, 0))
	again, e := New(g.cfg, g.db, g.tg, g.me, g.log)
	must(t, e)
	if again.groups[-100].mode != "on" {
		t.Fatal("mode lost")
	}
	for id, want := range map[int]string{77: "trusted", 88: "pending"} {
		var s string
		must(t, g.db.QueryRow("SELECT state FROM members WHERE uid=?", id).Scan(&s))
		if s != want {
			t.Fatal(id, s)
		}
	}
	must(t, g.private(ctx, &telegram.Message{From: &u, Text: "hello", MessageID: 32}))
	var mid int64
	must(t, g.db.QueryRow("SELECT max(mid) FROM routes WHERE uid=77").Scan(&mid))
	must(t, g.route(mid+1, 88))
	must(t, g.private(ctx, &telegram.Message{From: &telegram.User{ID: 9}, Reply: &telegram.Message{MessageID: mid}, MessageID: 42}))
	copies := f.matching("copyMessage")
	if len(copies) != 2 || copies[1]["chat_id"] != float64(77) {
		t.Fatal(fmt.Sprint(copies))
	}
	must(t, g.callback(ctx, &telegram.CallbackQuery{From: u, Data: "off", Message: &telegram.Message{Chat: telegram.Chat{ID: 77, Type: "private"}}}))
	if g.mode != "on" {
		t.Fatal("non-owner changed mode")
	}
}

func TestLocalRecoveryAndTimer(t *testing.T) {
	g, f := fixture(t)
	ctx := context.Background()
	var u telegram.Update
	must(t, json.Unmarshal([]byte(`{"update_id":4,"message":{"message_id":19,"message_thread_id":20,"chat":{"id":-100},"from":{"id":77},"photo":[{"file_id":"small"},{"file_id":"big"}],"caption":"original"}}`), &u))
	g.mode = "on"
	must(t, g.Handle(ctx, u))
	g.exec("UPDATE removed SET backup=-1")
	g.exec("UPDATE timers SET due=0")
	g.expire(ctx)
	must(t, g.decide(ctx, 77, "trusted", 1))
	photos := f.matching("sendPhoto")
	if len(photos) != 1 || photos[0]["photo"] != "big" || photos[0]["caption"] != "original" || photos[0]["message_thread_id"] != float64(20) {
		t.Fatal(photos)
	}
	if len(f.matching("deleteMessage")) < 2 {
		t.Fatal("timer failed")
	}
	var n int
	must(t, g.db.QueryRow("SELECT count(*) FROM removed WHERE saved IS NOT NULL").Scan(&n))
	if n != 0 {
		t.Fatal("retained restored content")
	}
}
