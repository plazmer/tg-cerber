package guard

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"tg_block/internal/telegram"
)

func TestMultiGroup(t *testing.T) {
	ctx := context.Background()
	g, f := unbound(t)
	owner := telegram.User{ID: 9}
	user := telegram.User{ID: 77, FirstName: "Ivan"}
	click := func(u telegram.User, mid int64, data string) {
		must(t, g.Handle(ctx, telegram.Update{CallbackQuery: &telegram.CallbackQuery{From: u, Data: data, Message: &telegram.Message{Chat: telegram.Chat{ID: u.ID, Type: "private"}, MessageID: mid}}}))
	}
	dm := func(u telegram.User, text string, reply *telegram.Message) {
		must(t, g.Handle(ctx, telegram.Update{Message: &telegram.Message{Chat: telegram.Chat{ID: u.ID, Type: "private"}, From: &u, Text: text, MessageID: 70, Reply: reply}}))
	}
	for _, id := range []int64{-111, -222} {
		chat := telegram.Chat{ID: id, Type: "supergroup", Title: fmt.Sprint(id), Username: fmt.Sprintf("chat%d", -id)}
		must(t, g.Handle(ctx, telegram.Update{Message: &telegram.Message{Chat: chat, From: &user, Text: "Hi"}}))
		var mid int64
		must(t, g.db.QueryRow("SELECT mid FROM discoveries WHERE gid=?", id).Scan(&mid))
		click(owner, mid, fmt.Sprintf("bind:%d", id))
	}
	if len(g.groups) != 2 {
		t.Fatal("second binding failed")
	}
	a, b := g.groups[-111], g.groups[-222]
	must(t, a.stageMembers(ctx, map[int64]telegram.User{11: {ID: 11, FirstName: "A"}}))
	must(t, b.stageMembers(ctx, map[int64]telegram.User{12: {ID: 12, FirstName: "B"}}))
	for _, id := range []int64{-111, -222} {
		var n int64
		must(t, g.db.QueryRow("SELECT nonce FROM candidates WHERE gid=?", id).Scan(&n))
		click(owner, 1, fmt.Sprintf("%d:sync:%d", id, n))
		click(owner, 1, fmt.Sprintf("%d:on", id))
	}
	if a.mode != "on" || b.mode != "on" {
		t.Fatal("sync isolation")
	}
	dm(owner, "/groups", nil)
	click(owner, 1, "-222:select")
	dm(owner, "/settings 20 30 40", nil)
	var welcome int
	must(t, g.db.QueryRow("SELECT welcome FROM groups WHERE gid=-111").Scan(&welcome))
	if welcome != 300 {
		t.Fatal("settings leaked")
	}
	for _, id := range []int64{-111, -222} {
		must(t, g.Handle(ctx, telegram.Update{Message: &telegram.Message{Chat: telegram.Chat{ID: id, Type: "supergroup"}, From: &user, MessageID: 15, Thread: -id, Text: "same id"}}))
	}
	var card int64
	must(t, g.db.QueryRow("SELECT card FROM members WHERE gid=-111 AND uid=77").Scan(&card))
	click(owner, card, "-111:allow:77:1")
	var state string
	var restored, marker int
	must(t, g.db.QueryRow("SELECT state,restored,marker FROM members JOIN removed USING(gid,uid) WHERE gid=-222 AND uid=77").Scan(&state, &restored, &marker))
	if state != "pending" || restored != 0 || marker != 0 {
		t.Fatal("status or restoration leaked", state, restored, marker)
	}
	copies := f.matching("copyMessage")
	if len(copies) != 3 || copies[2]["chat_id"] != float64(-111) || copies[2]["message_thread_id"] != float64(111) {
		t.Fatal(copies)
	}
	dm(owner, "/off", nil)
	if a.mode != "on" || b.mode != "off" {
		t.Fatal("card changed command target")
	}
	dm(owner, "reply", &telegram.Message{MessageID: card})
	var n int
	must(t, g.db.QueryRow("SELECT count(*) FROM events WHERE gid=-111 AND uid=77 AND action='ответ администратора'").Scan(&n))
	if n != 1 {
		t.Fatal("wrong reply context")
	}
	dm(user, "/start group_-222", nil)
	dm(user, "Question", nil)
	must(t, g.db.QueryRow("SELECT count(*) FROM events WHERE gid=-222 AND action='обращение'").Scan(&n))
	if n != 1 {
		t.Fatal("wrong contact context")
	}
	var replyID int64
	must(t, g.db.QueryRow("SELECT max(mid) FROM routes WHERE chat_id=77 AND gid=-111").Scan(&replyID))
	dm(user, "Reply to first group", &telegram.Message{MessageID: replyID})
	must(t, g.db.QueryRow("SELECT count(*) FROM events WHERE gid=-111 AND action='обращение'").Scan(&n))
	if n != 1 {
		t.Fatal("user reply routed to active group")
	}
	var gotLink, gotButton bool
	for _, call := range f.matching("sendMessage") {
		if strings.Contains(fmt.Sprint(call["text"]), "https://t.me/chat111") {
			gotLink = true
		}
		if strings.Contains(fmt.Sprint(call["reply_markup"]), "-111:allow:77:1") {
			gotButton = true
		}
	}
	if !gotLink || !gotButton {
		t.Fatal("missing link or callback scope")
	}
	again, err := New(g.cfg, g.db, g.tg, g.me, g.log)
	must(t, err)
	if again.groups[-111].mode != "on" || again.groups[-222].mode != "off" {
		t.Fatal("mode lost")
	}
}
