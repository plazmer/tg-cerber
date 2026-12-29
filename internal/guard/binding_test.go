package guard

import (
	"context"
	"testing"
	"tg_block/internal/telegram"
)

func TestOwnerBinding(t *testing.T) {
	ctx := context.Background()
	g, f := unbound(t)
	g.Start(ctx)
	g.CheckRights(ctx)
	g.Tick(ctx)
	if len(f.matching("getChatMember")) != 0 {
		t.Fatal("checked rights before binding")
	}
	a := telegram.Chat{ID: -123, Type: "supergroup", Title: "Alpha", Username: "alpha"}
	b := telegram.Chat{ID: -124, Type: "supergroup", Title: "Beta"}
	msg := telegram.Update{Message: &telegram.Message{Chat: a, Text: "hello", From: &telegram.User{ID: 33}}}
	must(t, g.Handle(ctx, msg))
	must(t, g.Handle(ctx, msg))
	must(t, g.Handle(ctx, telegram.Update{Self: &telegram.ChatMemberUpdate{Chat: b, NewChatMember: telegram.ChatMember{Status: "member"}}}))
	if len(f.matching("sendMessage")) != 3 || len(f.matching("restrictChatMember")) != 0 {
		t.Fatal("duplicate proposal or premature moderation")
	}
	var ma, mb int64
	must(t, g.db.QueryRow("SELECT mid FROM discoveries WHERE gid=?", a.ID).Scan(&ma))
	must(t, g.db.QueryRow("SELECT mid FROM discoveries WHERE gid=?", b.ID).Scan(&mb))
	click := func(uid, mid int64, data string) {
		must(t, g.Handle(ctx, telegram.Update{CallbackQuery: &telegram.CallbackQuery{From: telegram.User{ID: uid}, Message: &telegram.Message{Chat: telegram.Chat{ID: uid, Type: "private"}, MessageID: mid}, Data: data}}))
	}
	click(45, ma, "bind:-123")
	click(9, mb, "bind:-123")
	click(9, mb, "ignore:-124")
	click(9, mb, "bind:-124")
	if len(g.groups) != 0 {
		t.Fatal("unapproved binding")
	}
	var err error
	g, err = New(g.cfg, g.db, g.tg, g.me, g.log)
	must(t, err)
	click(9, ma, "bind:-123")
	if g.groups[a.ID] == nil || g.groups[a.ID].mode != "off" || !g.groups[a.ID].rights {
		t.Fatal("missing confirmation", g.groupID, g.mode)
	}
	click(9, mb, "bind:-124")
	again, err := New(g.cfg, g.db, g.tg, g.me, g.log)
	must(t, err)
	if len(again.groups) != 1 || again.groups[a.ID].mode != "off" {
		t.Fatal("binding not persisted")
	}
	again.groups[a.ID].mode = "on"
	msg.Message.Chat = b
	must(t, again.Handle(ctx, msg))
	if len(f.matching("restrictChatMember")) != 0 {
		t.Fatal("foreign moderation")
	}
}
