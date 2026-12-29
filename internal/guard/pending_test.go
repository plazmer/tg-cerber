package guard

import (
	"context"
	"testing"
	"tg_block/internal/telegram"
	"time"
)

func TestPendingDelivery(t *testing.T) {
	ctx := context.Background()
	g, f := unbound(t)
	g.cfg.GroupTimeout = time.Minute
	g.exec("INSERT INTO groups(gid,title) VALUES(-1,'A'),(-2,'B');INSERT INTO members(gid,uid,state) VALUES(-1,77,'trusted'),(-2,77,'pending')")
	restart := func() { t.Helper(); var err error; g, err = New(g.cfg, g.db, g.tg, g.me, g.log); must(t, err) }
	restart()
	user := telegram.User{ID: 77, FirstName: "Test"}
	send := func(mid int64) {
		t.Helper()
		must(t, g.direct(ctx, &telegram.Message{From: &user, MessageID: mid, Text: "question"}))
	}
	click := func(uid int64, data string) {
		t.Helper()
		must(t, g.callback(ctx, &telegram.CallbackQuery{From: telegram.User{ID: uid, FirstName: "Test"}, Data: "pending_dm:" + data, Message: &telegram.Message{MessageID: 100, Chat: telegram.Chat{ID: uid, Type: "private"}}}))
	}
	check := func(wantDrafts, wantSent int) {
		t.Helper()
		var n int
		must(t, g.db.QueryRow("SELECT count(*) FROM pending_dm").Scan(&n))
		if n != wantDrafts || len(f.matching("copyMessage")) != wantSent {
			t.Fatalf("drafts=%d sent=%d", n, len(f.matching("copyMessage")))
		}
	}
	send(10)
	send(11)
	check(2, 0)
	restart()
	click(88, "10:-1")
	click(77, "10:-999")
	check(2, 0)
	click(77, "11:cancel")
	click(77, "10:-2")
	click(77, "10:-1")
	check(0, 1)
	if f.matching("copyMessage")[0]["message_id"] != float64(10) {
		t.Fatal("wrong message")
	}
	g.exec("UPDATE dm_activity SET last_at=?", time.Now().Add(-40*time.Second).UnixNano())
	send(12)
	check(0, 2)
	var last int64
	must(t, g.db.QueryRow("SELECT last_at FROM dm_activity WHERE uid=77").Scan(&last))
	if time.Since(time.Unix(0, last)) > 10*time.Second {
		t.Fatal("activity not refreshed")
	}
	g.exec("UPDATE dm_activity SET last_at=?", time.Now().Add(-61*time.Second).UnixNano())
	send(13)
	check(1, 2)
	g.exec("UPDATE members SET state='banned' WHERE gid=-2")
	click(77, "13:-2")
	check(1, 2)
	click(77, "13:-1")
	check(0, 3)
	var n int
	must(t, g.db.QueryRow("SELECT count(*) FROM events WHERE gid=-2 AND action='обращение'").Scan(&n))
	if n != 2 {
		t.Fatal("wrong group")
	}
}
