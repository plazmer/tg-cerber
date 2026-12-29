package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"tg_block/internal/telegram"
	"time"
)

func (g *Guard) copy(ctx context.Context, from, mid, to, thread int64) (int64, error) {
	p := M{"chat_id": to, "from_chat_id": from, "message_id": mid}
	if thread > 1 {
		p["message_thread_id"] = thread
	}
	var msg telegram.Message
	err := g.api(ctx, "copyMessage", p, &msg)
	if err == nil && msg.MessageID == 0 {
		err = errors.New("missing message ID")
	}
	return msg.MessageID, err
}

func (g *Guard) capture(ctx context.Context, m *telegram.Message, state string) error {
	id, mid := m.From.ID, m.MessageID
	_, err := g.db.Exec("INSERT OR IGNORE INTO removed(gid,mid,uid,thread,saved) VALUES(?,?,?,?,?)", g.groupID, mid, id, m.Thread, m.Saved)
	if err != nil {
		return err
	}
	var backup int64
	var deleted bool
	if err = g.db.QueryRow("SELECT backup,deleted FROM removed WHERE gid=? AND mid=?", g.groupID, mid).Scan(&backup, &deleted); err != nil || deleted {
		return err
	}
	if backup == 0 {
		backup, err = g.copy(ctx, g.groupID, mid, g.cfg.OwnerID, 0)
		if err != nil {
			var api *telegram.APIError
			if len(m.Saved) > 0 {
				g.warn(err)
				g.warn(g.owner(ctx, fmt.Sprintf("⚠️ Не удалось переслать сообщение %d от %d. Сохранено в SQLite.", mid, id), nil))
			} else {
				if !errors.As(err, &api) || api.Code() != 400 {
					return err
				}
				g.warn(g.owner(ctx, fmt.Sprintf("⚠️ Telegram не разрешил копирование сообщения %d от %d. Восстановление недоступно.", mid, id), nil))
			}
			backup = -1
		}
		if _, err = g.db.Exec("UPDATE removed SET backup=? WHERE mid=?", backup, mid); err != nil {
			return err
		}
	}
	if backup > 0 {
		if err = g.route(backup, id); err != nil {
			return err
		}
		if g.started(id) {
			_, e := g.copy(ctx, g.cfg.OwnerID, backup, id, 0)
			g.warn(e)
		}
	}
	err = g.api(ctx, "deleteMessage", M{"chat_id": g.groupID, "message_id": mid}, nil)
	if err != nil && !strings.Contains(err.Error(), "message to delete not found") {
		return err
	}
	if _, err = g.db.Exec("UPDATE removed SET deleted=1 WHERE gid=? AND mid=?", g.groupID, mid); err != nil {
		return err
	}
	var recent int
	g.db.QueryRow("SELECT count(*) FROM events WHERE gid=? AND uid=? AND action='предупреждение' AND at>unixepoch()-60", g.groupID, id).Scan(&recent)
	g.event(id, fmt.Sprintf("удалено %d, тема %d", mid, m.Thread))
	if recent == 0 {
		text := "⛔ Ваше сообщение удалено. Вы ещё не утверждены, постинг закрыт. Пишите @praw2003."
		if state != "pending" {
			text = "⛔ Ваше сообщение удалено. Вы заблокированы. Пишите @praw2003."
		}
		g.warn(g.notice(ctx, id, m.Thread, "warning", text))
		g.dm(ctx, id, text)
		g.event(id, "предупреждение")
	}
	return nil
}

func (g *Guard) restore(ctx context.Context, id int64) error {
	for {
		var mid, thread, backup int64
		var name string
		var saved []byte
		err := g.db.QueryRow("SELECT mid,thread,backup,name,saved FROM removed JOIN members USING(gid,uid) JOIN people ON uid=id WHERE gid=? AND uid=? AND deleted=1 AND restored=0 AND (backup>0 OR saved IS NOT NULL) AND state='trusted' ORDER BY mid LIMIT 1", g.groupID, id).Scan(&mid, &thread, &backup, &name, &saved)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		p := M{"chat_id": g.groupID, "text": fmt.Sprintf("Сообщение от %s (%d)", name, id)}
		if thread > 1 {
			p["message_thread_id"] = thread
		}
		var marker int64
		if err = g.db.QueryRow("SELECT marker FROM removed WHERE gid=? AND mid=?", g.groupID, mid).Scan(&marker); err != nil {
			return err
		}
		if marker == 0 {
			var msg telegram.Message
			if err = g.api(ctx, "sendMessage", p, &msg); err != nil {
				return err
			}
			if _, err = g.db.Exec("UPDATE removed SET marker=? WHERE gid=? AND mid=?", msg.MessageID, g.groupID, mid); err != nil {
				return err
			}
		}
		if backup > 0 {
			_, err = g.copy(ctx, g.cfg.OwnerID, backup, g.groupID, thread)
			var api *telegram.APIError
			if err != nil && (len(saved) == 0 || !errors.As(err, &api) || api.Code() != 400) {
				return err
			}
		}
		if backup <= 0 || err != nil {
			var data M
			if err = json.Unmarshal(saved, &data); err != nil {
				return err
			}
			method, _ := data["method"].(string)
			delete(data, "method")
			data["chat_id"] = g.groupID
			if thread > 1 {
				data["message_thread_id"] = thread
			}
			if err = g.api(ctx, method, data, nil); err != nil {
				return err
			}
		}
		if _, err = g.db.Exec("UPDATE removed SET restored=1,saved=NULL WHERE gid=? AND mid=?", g.groupID, mid); err != nil {
			return err
		}
		g.event(id, fmt.Sprintf("возвращено %d", mid))
	}
}

func (g *Guard) started(id int64) bool {
	var yes bool
	return g.db.QueryRow("SELECT started FROM people WHERE id=?", id).Scan(&yes) == nil && yes
}
func (g *Guard) dm(ctx context.Context, id int64, text string) {
	if g.started(id) {
		g.warn(g.tg.SendMessage(ctx, id, g.heading()+text, g.markup(contact())))
	}
}

func (g *Guard) notice(ctx context.Context, id, thread int64, kind, text string) error {
	var seconds int
	if err := g.db.QueryRow("SELECT CASE ? WHEN 'welcome' THEN welcome WHEN 'warning' THEN warning ELSE approved END FROM groups WHERE gid=?", kind, g.groupID).Scan(&seconds); err != nil {
		return err
	}
	if seconds == 0 {
		return nil
	}
	p := M{"chat_id": g.groupID, "text": text, "ephemeral_message_parameters": M{"receiver_user_id": id}}
	if kind != "approved" {
		p["reply_markup"] = keys([]M{link("🐕 Запустить бота", "https://t.me/"+g.me.Username+fmt.Sprintf("?start=group_%d", g.groupID)), link("Администратор", "https://t.me/praw2003")})
	}
	if thread > 1 {
		p["message_thread_id"] = thread
	}
	var msg telegram.Message
	err := g.api(ctx, "sendMessage", p, &msg)
	if err != nil {
		var api *telegram.APIError
		if !errors.As(err, &api) || api.Code() != 400 {
			return err
		}
		delete(p, "ephemeral_message_parameters")
		p["text"] = fmt.Sprintf("<a href=\"tg://user?id=%d\">Участник</a>, %s", id, text)
		p["parse_mode"] = "HTML"
		if err = g.api(ctx, "sendMessage", p, &msg); err != nil {
			return err
		}
	}
	_, err = g.db.Exec("INSERT INTO timers VALUES(?,?,?,?,?,?)", g.groupID, id, msg.MessageID, msg.Ephemeral, kind, time.Now().Unix()+int64(seconds))
	return err
}
func (g *Guard) clear(ctx context.Context, id int64) {
	g.exec("UPDATE timers SET due=0 WHERE gid=? AND uid=?", g.groupID, id)
	g.expire(ctx)
}
func (g *Guard) exec(q string, args ...any) { _, err := g.db.Exec(q, args...); g.warn(err) }
func (g *Guard) expire(ctx context.Context) {
	for {
		var row, id, mid, e int64
		if g.db.QueryRow("SELECT rowid,uid,mid,ephemeral FROM timers WHERE gid=? AND due<=unixepoch() LIMIT 1", g.groupID).Scan(&row, &id, &mid, &e) != nil {
			return
		}
		method := "deleteMessage"
		p := M{"chat_id": g.groupID, "message_id": mid}
		if e != 0 {
			method = "deleteEphemeralMessage"
			p = M{"chat_id": g.groupID, "receiver_user_id": id, "ephemeral_message_id": e}
		}
		err := g.api(ctx, method, p, nil)
		var api *telegram.APIError
		if err != nil && (!errors.As(err, &api) || api.Code() != 400) {
			g.warn(err)
			return
		}
		if _, err = g.db.Exec("DELETE FROM timers WHERE rowid=?", row); err != nil {
			g.warn(err)
			return
		}
	}
}
