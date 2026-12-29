package guard

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"tg_block/internal/config"
	"tg_block/internal/telegram"
	"time"
)

func (g *Guard) attach(id int64, title, user, mode string) *Guard {
	child := *g
	child.groupID, child.title, child.username, child.mode = id, title, user, mode
	g.groups[id] = &child
	return &child
}
func (g *Guard) heading() string {
	if g.groupID == 0 {
		return ""
	}
	title := strings.Join(strings.Fields(g.title), " ")
	if title == "" {
		title = strconv.FormatInt(g.groupID, 10)
	}
	if g.username != "" {
		title += " • https://t.me/" + g.username
	}
	return "👥 " + title + "\n"
}

// A callback always uses the group encoded when the keyboard was created.
func (g *Guard) markup(k M) M {
	if g.groupID == 0 || k == nil {
		return k
	}
	rows, _ := k["inline_keyboard"].([][]M)
	for _, row := range rows {
		for _, btn := range row {
			if data, ok := btn["callback_data"].(string); ok {
				btn["callback_data"] = fmt.Sprintf("%d:%s", g.groupID, data)
			}
		}
	}
	return k
}

const profileSQL = "INSERT INTO people(id,first_name,last_name,username,name) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET first_name=excluded.first_name,last_name=excluded.last_name,username=excluded.username,name=excluded.name WHERE excluded.name<>'' AND people.name<>excluded.name"

func (g *Guard) savePerson(u telegram.User) error {
	_, err := g.db.Exec(profileSQL, u.ID, u.FirstName, u.LastName, u.Username, label(u))
	return err
}
func (g *Guard) choices(uid int64) ([]int64, error) {
	var ids []int64
	if uid == g.cfg.OwnerID {
		for gid := range g.groups {
			ids = append(ids, gid)
		}
	} else {
		rows, err := g.db.Query("SELECT gid FROM members WHERE uid=?", uid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				return nil, err
			}
			if g.groups[id] != nil {
				ids = append(ids, id)
			}
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}
func (g *Guard) listGroups(ctx context.Context, uid int64) error {
	ids, err := g.choices(uid)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		if uid == g.cfg.OwnerID {
			return g.waiting(ctx)
		}
		return g.tg.SendMessage(ctx, uid, "Нет доступных групп. Пишите @praw2003.", nil)
	}
	var rows [][]M
	for _, id := range ids {
		child := g.groups[id]
		text := child.title
		if text == "" {
			text = strconv.FormatInt(id, 10)
		}
		if uid == g.cfg.OwnerID {
			var n int
			if err = g.db.QueryRow("SELECT count(*) FROM members WHERE gid=?", id).Scan(&n); err != nil {
				return err
			}
			text = fmt.Sprintf("%s • %s • %d в базе", text, child.mode, n)
		}
		rows = append(rows, []M{button(text, fmt.Sprintf("%d:select", id))})
	}
	return g.tg.SendMessage(ctx, uid, "Выберите группу для команд и сообщений.", keys(rows...))
}
func (g *Guard) selectGroup(uid, gid int64) error {
	tx, err := g.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE people SET active_gid=? WHERE id=?", gid, uid); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO dm_activity(uid,last_at) VALUES(?,?)", uid, time.Now().UnixNano()); err != nil {
		return err
	}
	return tx.Commit()
}

func (g *Guard) direct(ctx context.Context, m *telegram.Message) error {
	uid := m.From.ID
	if err := g.savePerson(*m.From); err != nil {
		return err
	}
	g.exec("UPDATE people SET started=1 WHERE id=?", uid)
	if m.Text == "/groups" {
		if err := g.selectGroup(uid, 0); err != nil {
			return err
		}
		return g.listGroups(ctx, uid)
	}
	if m.Reply != nil {
		var gid int64
		if err := g.db.QueryRow("SELECT gid FROM routes WHERE chat_id=? AND mid=?", uid, m.Reply.MessageID).Scan(&gid); err != nil && err != sql.ErrNoRows {
			return err
		}
		if child := g.groups[gid]; child != nil {
			if uid != g.cfg.OwnerID {
				if err := g.selectGroup(uid, gid); err != nil {
					return err
				}
			}
			return child.private(ctx, m)
		}
		if uid == g.cfg.OwnerID {
			return g.owner(ctx, "У этого сообщения нет адресата.", nil)
		}
		// An unrecognised reply follows the normal group selection rules.
	}
	ids, err := g.choices(uid)
	if err != nil {
		return err
	}
	var selected int64
	if strings.HasPrefix(m.Text, "/start group_") {
		selected, _ = strconv.ParseInt(strings.TrimPrefix(m.Text, "/start group_"), 10, 64)
	} else if len(ids) == 1 {
		selected = ids[0]
	} else if m.Text != "/start" {
		timeout := g.cfg.GroupTimeout
		if timeout == 0 {
			timeout = config.DefaultGroupTimeout
		}
		if err = g.db.QueryRow("SELECT CASE WHEN id=? OR last_at>? THEN coalesce(active_gid,0) ELSE 0 END FROM people LEFT JOIN dm_activity ON id=uid WHERE id=?", g.cfg.OwnerID, time.Now().Add(-timeout).UnixNano(), uid).Scan(&selected); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if id == selected {
			if len(ids) > 1 && (uid == g.cfg.OwnerID || m.Text != "/status") {
				if err = g.selectGroup(uid, id); err != nil {
					return err
				}
			}
			return g.groups[id].private(ctx, m)
		}
	}
	if err = g.selectGroup(uid, 0); err != nil {
		return err
	}
	if uid != g.cfg.OwnerID && len(ids) > 1 && m.Content() && !strings.HasPrefix(m.Text, "/start") && m.Text != "/status" {
		return g.deferMessage(ctx, m, ids)
	}
	return g.listGroups(ctx, uid)
}

func (g *Guard) Handle(ctx context.Context, u telegram.Update) error {
	var chat telegram.Chat
	switch {
	case u.CallbackQuery != nil:
		return g.callback(ctx, u.CallbackQuery)
	case u.Message != nil:
		chat = u.Message.Chat
		if chat.Type == "private" && u.Message.From != nil && chat.ID == u.Message.From.ID {
			return g.direct(ctx, u.Message)
		}
	case u.Self != nil:
		chat = u.Self.Chat
	case u.ChatMember != nil:
		chat = u.ChatMember.Chat
	default:
		return nil
	}
	child := g.groups[chat.ID]
	if child == nil {
		return g.discover(ctx, u)
	}
	if chat.Title != "" && (chat.Title != child.title || chat.Username != child.username) {
		if _, err := g.db.Exec("UPDATE groups SET title=?,username=? WHERE gid=?", chat.Title, chat.Username, chat.ID); err != nil {
			return err
		}
		child.title, child.username = chat.Title, chat.Username
	}
	return child.handleGroup(ctx, u)
}

func (g *Guard) callback(ctx context.Context, c *telegram.CallbackQuery) error {
	uid := c.From.ID
	if c.Message == nil || c.Message.Chat.Type != "private" || c.Message.Chat.ID != uid {
		return nil
	}
	g.warn(g.tg.AnswerCallback(ctx, c.ID, ""))
	args := strings.Split(c.Data, ":")
	owner := uid == g.cfg.OwnerID
	if !owner && args[0] == "pending_dm" {
		return g.resolveMessage(ctx, c, args)
	}
	if owner && (args[0] == "bind" || args[0] == "ignore") {
		return g.bindingChoice(ctx, c, args)
	}
	if len(args) < 2 {
		return nil
	}
	gid, err := strconv.ParseInt(args[0], 10, 64)
	child := g.groups[gid]
	if err != nil || child == nil {
		return nil
	}
	args = args[1:]
	if !owner {
		var state string
		if g.db.QueryRow("SELECT state FROM members WHERE gid=? AND uid=?", gid, uid).Scan(&state) != nil {
			return nil
		}
		if args[0] != "select" && args[0] != "write" && args[0] != "mine" {
			return nil
		}
	}
	if args[0] == "select" || !owner {
		if err = g.savePerson(c.From); err != nil {
			return err
		}
		if err = g.selectGroup(uid, gid); err != nil {
			return err
		}
		if owner {
			child.check(ctx)
			return child.status(ctx)
		}
		if args[0] == "write" {
			var state string
			if err = g.db.QueryRow("SELECT state FROM members WHERE gid=? AND uid=?", gid, uid).Scan(&state); err != nil {
				return err
			}
			if state != "banned" {
				return g.tg.SendMessage(ctx, uid, child.heading()+"Напишите сообщение сюда. Оно будет передано администратору.", nil)
			}
		}
		return child.private(ctx, &telegram.Message{From: &c.From, Text: "/status"})
	}
	if args[0] == "sync" && len(args) == 2 {
		n, e := strconv.ParseInt(args[1], 10, 64)
		if e != nil {
			return nil
		}
		return child.confirm(ctx, n)
	}
	var rev int64
	if args[0] == "allow" || args[0] == "block" || args[0] == "ban" {
		if len(args) != 3 {
			return nil
		}
		rev, err = strconv.ParseInt(args[2], 10, 64)
		if err != nil || rev <= 0 {
			return nil
		}
	}
	return child.command(ctx, args, rev)
}
