package guard

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"tg_block/internal/telegram"
	"time"
)

func keys(rows ...[]M) M         { return M{"inline_keyboard": rows} }
func link(text, url string) M    { return M{"text": text, "url": url} }
func button(text, data string) M { return M{"text": text, "callback_data": data} }
func menu() M {
	return keys([]M{button("Синхронизация", "sync"), button("Статус", "status")}, []M{button("Включить", "on"), button("Наблюдение", "monitor"), button("Выключить", "off")}, []M{button("Ожидают", "pending"), button("Блокировки", "blocked"), button("Настройки", "settings")})
}
func contact() M {
	return keys([]M{button("Написать через бота", "write"), link("@praw2003", "https://t.me/praw2003")}, []M{button("Мой статус", "mine")})
}
func label(u telegram.User) string {
	s := strings.ReplaceAll(strings.Join(strings.Fields(u.FirstName+" "+u.LastName), " "), "@", "＠")
	if u.Username != "" {
		s += " @" + u.Username
	}
	return strings.TrimSpace(s)
}
func profile(id int64, name string) M {
	url := fmt.Sprintf("tg://user?id=%d", id)
	if i := strings.LastIndex(name, " @"); i >= 0 && !strings.Contains(name[i+2:], " ") {
		url = "https://t.me/" + name[i+2:]
	}
	return link("Открыть профиль", url)
}

var titles = map[string]string{"trusted": "✅ Вы приняты, добро пожаловать!", "pending": "🟡 Вы временно заблокированы до подтверждения.", "blocked": "🔒 Вы заблокированы.", "banned": "⛔ Вход запрещён.", "": "Для проверки вступите в группу."}

func (g *Guard) route(mid, id int64) error {
	return g.saveRoute(g.cfg.OwnerID, mid, id)
}
func (g *Guard) saveRoute(chat, mid, id int64) error {
	_, err := g.db.Exec("INSERT OR REPLACE INTO routes VALUES(?,?,?,?)", chat, mid, g.groupID, id)
	return err
}
func (g *Guard) card(ctx context.Context, id int64) error {
	var name, state string
	var mid, rev, created int64
	var n int
	err := g.db.QueryRow("SELECT name,state,card,rev,created,(SELECT count(*) FROM removed WHERE removed.gid=members.gid AND removed.uid=members.uid AND deleted AND NOT restored) FROM members JOIN people ON id=uid WHERE gid=? AND uid=?", g.groupID, id).Scan(&name, &state, &mid, &rev, &created, &n)
	if err != nil {
		return err
	}
	started := "не запущен"
	if g.started(id) {
		started = "запущен"
	}
	text := g.heading() + fmt.Sprintf("🐕 %s\nID %d • %s UTC\n%s • Бот %s\nПерехвачено: %d", name, id, time.Unix(created, 0).UTC().Format("02.01.2006 15:04"), state, started, n)
	suffix := fmt.Sprintf(":%d:%d", id, rev)
	rows := [][]M{{profile(id, name), button("История", fmt.Sprintf("history:%d", id))}}
	var actions []M
	if state != "trusted" {
		actions = append(actions, button("🟢 Разблокировать", "allow"+suffix))
	}
	if state != "blocked" && state != "banned" {
		actions = append(actions, button("🔴 Заблокировать", "block"+suffix))
	}
	if state != "banned" {
		actions = append(actions, button("⚫ Бан", "ban"+suffix))
	}
	rows = append(rows, actions)
	k := g.markup(keys(rows...))
	if mid != 0 {
		err = g.tg.EditMessageText(ctx, g.cfg.OwnerID, mid, text, k)
		if err == nil || strings.Contains(err.Error(), "message is not modified") {
			return nil
		}
		if !strings.Contains(err.Error(), "message to edit not found") {
			return err
		}
	}
	msg, err := g.tg.SendMessageWithResult(ctx, g.cfg.OwnerID, text, k)
	if err != nil {
		return err
	}
	if err = g.route(msg.MessageID, id); err != nil {
		return err
	}
	_, err = g.db.Exec("UPDATE members SET card=? WHERE gid=? AND uid=?", msg.MessageID, g.groupID, id)
	return err
}
func (g *Guard) private(ctx context.Context, m *telegram.Message) error {
	id := m.From.ID
	if id == g.cfg.OwnerID {
		if m.Reply != nil {
			var dest int64
			if g.db.QueryRow("SELECT uid FROM routes WHERE chat_id=? AND gid=? AND mid=?", id, g.groupID, m.Reply.MessageID).Scan(&dest) != nil {
				return g.owner(ctx, "У этого сообщения нет адресата.", nil)
			}
			header, e := g.tg.SendMessageWithResult(ctx, dest, g.heading()+"Ответ администратора", g.markup(contact()))
			if e == nil {
				g.warn(g.saveRoute(dest, header.MessageID, dest))
			} else {
				g.warn(e)
			}
			out, err := g.copy(ctx, id, m.MessageID, dest, 0)
			if err != nil {
				g.warn(err)
				return g.owner(ctx, "Ответ не доставлен. Возможно, пользователь ещё не запустил бота.", nil)
			}
			g.warn(g.saveRoute(dest, out, dest))
			g.exec("UPDATE dm_activity SET last_at=? WHERE uid=? AND EXISTS(SELECT 1 FROM people WHERE id=? AND active_gid=?)", time.Now().UnixNano(), dest, dest, g.groupID)
			g.event(dest, "ответ администратора")
			return nil
		}
		if strings.HasPrefix(m.Text, "/") {
			return g.command(ctx, strings.Fields(strings.TrimPrefix(m.Text, "/")), 0)
		}
		return g.owner(ctx, "Для отправки используйте Reply на карточку или обращение.", menu())
	}
	var state string
	g.db.QueryRow("SELECT state FROM members WHERE gid=? AND uid=?", g.groupID, id).Scan(&state)
	if err := g.savePerson(*m.From); err != nil {
		return err
	}
	g.exec("UPDATE people SET started=1 WHERE id=?", id)
	if strings.HasPrefix(m.Text, "/start") || m.Text == "/status" {
		g.clear(ctx, id)
		if state == "pending" || state == "blocked" {
			g.warn(g.card(ctx, id))
		}
		if state == "banned" || state == "" {
			return g.tg.SendMessage(ctx, id, g.heading()+titles[state]+" Пишите @praw2003.", nil)
		}
		return g.tg.SendMessage(ctx, id, g.heading()+titles[state]+" Пишите @praw2003 или отправьте сообщение сюда.", g.markup(contact()))
	}
	if state == "" || state == "banned" {
		return g.tg.SendMessage(ctx, id, g.heading()+titles[state]+" Пишите @praw2003.", nil)
	}
	err := g.relay(ctx, m, state)
	if errors.Is(err, errLimit) {
		return g.tg.SendMessage(ctx, id, "Лимит обращений исчерпан. Повторите через минуту.", nil)
	}
	return err
}

var errLimit = errors.New("contact rate limit reached")

func (g *Guard) relay(ctx context.Context, m *telegram.Message, state string) error {
	id := m.From.ID
	var n int
	if err := g.db.QueryRow("SELECT count(*) FROM events WHERE gid=? AND uid=? AND action='обращение' AND at>unixepoch()-60", g.groupID, id).Scan(&n); err != nil {
		return err
	}
	if n >= 5 {
		return errLimit
	}
	head, err := g.tg.SendMessageWithResult(ctx, g.cfg.OwnerID, g.heading()+fmt.Sprintf("💬 %s • %d • %s\nОтветьте через Reply.", label(*m.From), id, state), g.markup(keys([]M{profile(id, label(*m.From)), button("Карточка", fmt.Sprintf("card:%d", id))})))
	if err != nil {
		return err
	}
	if err = g.route(head.MessageID, id); err != nil {
		return err
	}
	mid, err := g.copy(ctx, id, m.MessageID, g.cfg.OwnerID, 0)
	var api *telegram.APIError
	if len(m.Saved) > 0 && errors.As(err, &api) && api.Code() == 400 {
		mid, err = g.resendDM(ctx, m.Saved)
	}
	if err != nil {
		return err
	}
	g.event(id, "обращение")
	return g.route(mid, id)
}
func (g *Guard) status(ctx context.Context) error {
	var trusted, pending, blocked, banned int
	if err := g.db.QueryRow("SELECT count(*) FILTER(WHERE state='trusted'), count(*) FILTER(WHERE state='pending'),count(*) FILTER(WHERE state='blocked'),count(*) FILTER(WHERE state='banned') FROM members WHERE gid=?", g.groupID).Scan(&trusted, &pending, &blocked, &banned); err != nil {
		return err
	}
	var queued, failed int
	if err := g.db.QueryRow("SELECT count(*),count(*) FILTER(WHERE attempts>=5) FROM inbox").Scan(&queued, &failed); err != nil {
		return err
	}
	var info struct {
		Pending int   `json:"pending_update_count"`
		Last    int64 `json:"last_error_date"`
		URL     string
	}
	err := g.api(ctx, "getWebhookInfo", M{}, &info)
	s := fmt.Sprintf("🐕 Цербер • %s • %s\nПрава в порядке: %t • MTProto настроен: %t\nДоверенных %d • ожидают %d • блокировки %d • бан %d", g.mode, g.cfg.Mode, g.rights, g.cfg.APIID > 0 && g.cfg.APIHash != "", trusted, pending, blocked, banned)
	if err == nil {
		s += fmt.Sprintf("\nWebhook: %t • очередь Telegram: %d", info.URL != "", info.Pending)
		if info.Last > 0 {
			s += "\nОшибка webhook: " + time.Unix(info.Last, 0).UTC().String()
		}
	} else {
		s += "\nСтатус Telegram недоступен"
	}
	s += fmt.Sprintf("\nГруппа: %d", g.groupID)
	s += fmt.Sprintf("\nОчередь SQLite: %d • с ошибкой: %d", queued, failed)
	if trusted == 0 {
		s += "\nНет доверенных ID. Выполните /sync и подтвердите список."
	}
	return g.owner(ctx, s, menu())
}
func (g *Guard) command(ctx context.Context, args []string, rev int64) error {
	if len(args) == 0 {
		return nil
	}
	var id int64
	if len(args) > 1 {
		id, _ = strconv.ParseInt(args[1], 10, 64)
	}
	cmd := args[0]
	switch cmd {
	case "start", "status":
		g.check(ctx)
		return g.status(ctx)
	case "sync":
		return g.syncMembers(ctx)
	case "on", "off", "monitor":
		if cmd == "on" {
			var count int
			if err := g.db.QueryRow("SELECT count(*) FROM members WHERE gid=? AND state='trusted'", g.groupID).Scan(&count); err != nil {
				return err
			}
			if count == 0 || !g.check(ctx) {
				return g.owner(ctx, "Нужны доверенные ID (/sync) и права на удаление и ограничение.", menu())
			}
		}
		if _, err := g.db.Exec("UPDATE groups SET mode=? WHERE gid=?", cmd, g.groupID); err != nil {
			return err
		}
		g.mode = cmd
		g.event(0, cmd)
		return g.status(ctx)
	case "settings":
		if len(args) == 4 {
			a, e := strconv.Atoi(args[1])
			b, f := strconv.Atoi(args[2])
			c, h := strconv.Atoi(args[3])
			if e != nil || f != nil || h != nil || min(a, b, c) < 0 || max(a, b, c) > 86400 {
				return g.owner(ctx, "Введите три числа от 0 до 86400.", nil)
			}
			if _, err := g.db.Exec("UPDATE groups SET welcome=?,warning=?,approved=? WHERE gid=?", a, b, c, g.groupID); err != nil {
				return err
			}
		}
		var a, b, c int
		if err := g.db.QueryRow("SELECT welcome,warning,approved FROM groups WHERE gid=?", g.groupID).Scan(&a, &b, &c); err != nil {
			return err
		}
		return g.owner(ctx, fmt.Sprintf("Таймеры в секундах (приветствие, предупреждение, одобрение)\n/settings %d %d %d\n0 отключает уведомление.\n/allow ID • /block ID • /ban ID • /history ID", a, b, c), menu())
	case "allow", "block", "ban":
		if id > 0 {
			return g.decide(ctx, id, map[string]string{"allow": "trusted", "block": "blocked", "ban": "banned"}[cmd], rev)
		}
	case "card":
		if id > 0 {
			var mid int64
			if g.db.QueryRow("SELECT card FROM members WHERE gid=? AND uid=?", g.groupID, id).Scan(&mid) != nil {
				return g.owner(ctx, "Участник не найден в этой группе.", nil)
			}
			return g.card(ctx, id)
		}
	case "pending", "blocked", "history":
		q := "SELECT printf('%d %s %s',id,state,name) FROM members JOIN people ON id=uid WHERE gid=? AND state='pending' ORDER BY id"
		params := []any{g.groupID}
		if cmd == "blocked" {
			q = "SELECT printf('%d %s %s',id,state,name) FROM members JOIN people ON id=uid WHERE gid=? AND state IN ('blocked','banned') ORDER BY id"
		}
		if cmd == "history" {
			q = "SELECT datetime(at,'unixepoch')||' '||action FROM events WHERE gid=? AND uid=? ORDER BY rowid DESC LIMIT 50"
			params = []any{g.groupID, id}
		}
		rows, err := g.db.Query(q, params...)
		if err != nil {
			return err
		}
		defer rows.Close()
		text := cmd + "\n"
		for rows.Next() {
			var line string
			if err = rows.Scan(&line); err != nil {
				return err
			}
			if len(text)+len(line) > 3500 {
				if err = g.owner(ctx, text, nil); err != nil {
					return err
				}
				text = ""
			}
			text += line + "\n"
		}
		if err = rows.Err(); err != nil {
			return err
		}
		return g.owner(ctx, text+"\n/card ID", nil)
	}
	return g.owner(ctx, "Проверьте команду и ID.", menu())
}
