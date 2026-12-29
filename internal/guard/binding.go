package guard

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"tg_block/internal/telegram"
)

func (g *Guard) waiting(ctx context.Context) error {
	return g.owner(ctx, "Группа ещё не привязана. Добавьте меня в супергруппу или отправьте там /start@"+g.me.Username+". Подтвердите привязку здесь, в личном чате.", nil)
}

// Discover each unknown group independently of existing bindings.
func (g *Guard) discover(ctx context.Context, u telegram.Update) error {
	var chat telegram.Chat
	switch {
	case u.Self != nil:
		chat = u.Self.Chat
		if s := u.Self.NewChatMember.Status; s == "left" || s == "kicked" {
			_, err := g.db.Exec("DELETE FROM discoveries WHERE gid=? AND ignored=0", chat.ID)
			return err
		}
	case u.ChatMember != nil:
		chat = u.ChatMember.Chat
	case u.Message != nil:
		chat = u.Message.Chat
	default:
		return nil
	}
	if chat.Type != "supergroup" || chat.ID >= 0 {
		return nil
	}
	var ignored bool
	err := g.db.QueryRow("SELECT ignored FROM discoveries WHERE gid=?", chat.ID).Scan(&ignored)
	if err == nil {
		if ignored || u.Message == nil || u.Message.From == nil || u.Message.From.ID != g.cfg.OwnerID || u.Message.Text != "/start@"+g.me.Username {
			return nil
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	var n int
	count := "неизвестно"
	if err = g.api(ctx, "getChatMemberCount", M{"chat_id": chat.ID}, &n); err == nil {
		count = strconv.Itoa(n)
	} else {
		g.warn(err)
	}
	name := strings.Join(strings.Fields(chat.Title), " ")
	if chat.Username != "" {
		name += " @" + chat.Username
	}
	text := fmt.Sprintf("🐕 Обнаружена супергруппа\n%s\nID %d\nУчастников: %s\n\nПривязать группу к Церберу?", name, chat.ID, count)
	suffix := fmt.Sprintf(":%d", chat.ID)
	msg, err := g.tg.SendMessageWithResult(ctx, g.cfg.OwnerID, text, keys([]M{button("✅ Привязать", "bind"+suffix), button("Игнорировать", "ignore"+suffix)}))
	if err != nil {
		return err
	}
	_, err = g.db.Exec("INSERT OR REPLACE INTO discoveries(gid,title,username,mid) VALUES(?,?,?,?)", chat.ID, chat.Title, chat.Username, msg.MessageID)
	return err
}

// callback has verified the sender and private chat. Match the exact proposal too.
func (g *Guard) bindingChoice(ctx context.Context, c *telegram.CallbackQuery, args []string) error {
	if len(args) != 2 {
		return nil
	}
	id, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || id >= 0 {
		return nil
	}
	mid := c.Message.MessageID
	if args[0] == "ignore" {
		r, err := g.db.Exec("UPDATE discoveries SET ignored=1 WHERE gid=? AND mid=? AND ignored=0", id, mid)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil
		}
		return g.tg.EditMessageText(ctx, g.cfg.OwnerID, mid, fmt.Sprintf("Группа %d проигнорирована.", id), telegram.ClearReplyMarkup())
	}
	var title, user string
	err = g.db.QueryRow("SELECT title,username FROM discoveries WHERE gid=? AND mid=? AND ignored=0", id, mid).Scan(&title, &user)
	if err == sql.ErrNoRows || g.groups[id] != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = g.db.Exec("INSERT INTO groups(gid,title,username) VALUES(?,?,?)", id, title, user); err != nil {
		return err
	}
	child := g.attach(id, title, user, "off")
	child.event(0, "привязка")
	g.exec("DELETE FROM discoveries WHERE gid=?", id)
	g.warn(g.tg.EditMessageText(ctx, g.cfg.OwnerID, mid, child.heading()+"✅ Группа привязана. Защита выключена.", telegram.ClearReplyMarkup()))
	child.check(ctx)
	return child.status(ctx)
}
