package guard

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/gotd/td/session"
	"tg_block/internal/config"
	"tg_block/internal/telegram"
)

type M = map[string]any
type Guard struct {
	groupID         int64
	cfg             config.Config
	db              *sql.DB
	tg              *telegram.Client
	me              *telegram.User
	log             *slog.Logger
	session         *session.StorageMemory
	groups          map[int64]*Guard
	title, username string
	mode            string
	rights          bool
}

func New(cfg config.Config, db *sql.DB, tg *telegram.Client, me *telegram.User, log *slog.Logger) (*Guard, error) {
	g := &Guard{cfg: cfg, db: db, tg: tg, me: me, log: log, session: &session.StorageMemory{}, groups: make(map[int64]*Guard)}
	rows, err := db.Query("SELECT gid,title,username,mode FROM groups")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var title, user, mode string
		if err = rows.Scan(&id, &title, &user, &mode); err != nil {
			return nil, err
		}
		g.attach(id, title, user, mode)
	}
	return g, rows.Err()
}
func (g *Guard) api(ctx context.Context, method string, p M, out any) error {
	return g.tg.Call(ctx, method, p, out)
}
func (g *Guard) owner(ctx context.Context, text string, k M) error {
	return g.tg.SendMessage(ctx, g.cfg.OwnerID, g.heading()+text, g.markup(k))
}
func (g *Guard) event(id int64, action string) {
	g.log.Debug("moderation", "group_id", g.groupID, "user_id", id, "action", action)
	if _, err := g.db.Exec("INSERT INTO events(gid,uid,action) VALUES(?,?,?)", g.groupID, id, action); err != nil {
		g.log.Error("audit", "error", err)
	}
}
func (g *Guard) warn(err error) {
	if err != nil {
		g.log.Warn("secondary action failed", "error", err)
	}
}
func (g *Guard) member(ctx context.Context, id int64) (telegram.ChatMember, error) {
	var m telegram.ChatMember
	err := g.api(ctx, "getChatMember", M{"chat_id": g.groupID, "user_id": id}, &m)
	return m, err
}
func admin(s string) bool { return s == "administrator" || s == "creator" }
func (g *Guard) check(ctx context.Context) bool {
	m, err := g.member(ctx, g.me.ID)
	g.warn(err)
	g.rights = err == nil && admin(m.Status) && m.Delete && m.Restrict
	return g.rights
}
func (g *Guard) Start(ctx context.Context) {
	for _, child := range g.groups {
		child.check(ctx)
	}
	if len(g.groups) == 1 {
		for _, child := range g.groups {
			g.warn(child.status(ctx))
		}
		return
	}
	g.warn(g.listGroups(ctx, g.cfg.OwnerID))
}

func (g *Guard) handleGroup(ctx context.Context, u telegram.Update) error {
	switch {
	case u.Self != nil && u.Self.Chat.ID == g.groupID:
		if !g.check(ctx) {
			return g.owner(ctx, "⚠️ Для защиты нужны права администратора на ограничение участников и удаление сообщений.", menu())
		}
		return g.status(ctx)
	case u.ChatMember != nil:
		m := u.ChatMember
		if m.Chat.ID != g.groupID {
			return nil
		}
		old, n := m.OldChatMember, m.NewChatMember
		if (old.Status == "left" || old.Status == "kicked" || old.Status == "restricted" && !old.Member) && (n.Status == "member" || n.Status == "restricted" && n.Member) {
			return g.group(ctx, n.User, nil)
		}
	case u.Message != nil:
		m := u.Message
		if m.Chat.ID != g.groupID {
			return nil
		}
		if len(m.Join) > 0 {
			for _, p := range m.Join {
				if err := g.group(ctx, p, nil); err != nil {
					return err
				}
			}
			return nil
		}
		if m.From != nil && m.SenderChat == nil && m.Content() {
			return g.group(ctx, *m.From, m)
		}
	}
	return nil
}

func (g *Guard) group(ctx context.Context, u telegram.User, m *telegram.Message) error {
	if u.ID <= 0 {
		return nil
	}
	var state, previous string
	var card int64
	err := g.db.QueryRow("SELECT state,card,coalesce(name,'') FROM members JOIN people ON id=uid WHERE gid=? AND uid=?", g.groupID, u.ID).Scan(&state, &card, &previous)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if state != "" && label(u) != previous {
		if err = g.savePerson(u); err != nil {
			return err
		}
	}
	if g.mode == "off" || u.IsBot || u.ID == g.cfg.OwnerID || state == "trusted" {
		return nil
	}
	member, err := g.member(ctx, u.ID)
	if err != nil {
		return err
	}
	if admin(member.Status) {
		return nil
	}
	if g.mode == "monitor" {
		return g.owner(ctx, fmt.Sprintf("🟡 Наблюдение • %s (%d) • ограничил бы участника, удаление сообщения: %t", label(u), u.ID, m != nil), nil)
	}
	if state == "" {
		state = "pending"
		g.event(u.ID, "вступление")
	}
	if err = g.savePerson(u); err != nil {
		return err
	}
	_, err = g.db.Exec("INSERT INTO members(gid,uid,state,dirty) VALUES(?,?,?,1) ON CONFLICT(gid,uid) DO UPDATE SET dirty=1", g.groupID, u.ID, state)
	if err != nil {
		return err
	}
	restriction := g.enforce(ctx, u.ID, state)
	if restriction != nil {
		g.warn(restriction)
		g.exec("UPDATE members SET retry=unixepoch()+30 WHERE gid=? AND uid=?", g.groupID, u.ID)
		g.warn(g.owner(ctx, fmt.Sprintf("⚠️ Не удалось ограничить %d. Повторю автоматически.", u.ID), nil))
	}
	if m != nil {
		if err = g.capture(ctx, m, state); err != nil {
			return err
		}
	}
	if card == 0 || m != nil {
		if err = g.card(ctx, u.ID); err != nil {
			return err
		}
	}
	if state == "pending" && card == 0 {
		if !g.started(u.ID) {
			g.warn(g.notice(ctx, u.ID, 0, "welcome", "Добро пожаловать! Публикация временно закрыта. Запустите Цербера или напишите @praw2003."))
		}
		g.dm(ctx, u.ID, "Вы временно заблокированы. Пишите @praw2003 или отправьте сообщение сюда.")
	}
	return nil
}

func (g *Guard) enforce(ctx context.Context, id int64, state string) error {
	p := M{"chat_id": g.groupID, "user_id": id}
	var err error
	if state == "banned" {
		err = g.tg.Ban(ctx, g.groupID, id)
	} else {
		perms := M{"can_send_messages": false}
		if state == "trusted" {
			for _, key := range []string{"messages", "audios", "documents", "photos", "videos", "video_notes", "voice_notes", "polls", "other_messages"} {
				perms["can_send_"+key] = true
			}
			for _, key := range []string{"can_add_web_page_previews", "can_change_info", "can_invite_users", "can_pin_messages", "can_manage_topics", "can_edit_tag", "can_react_to_messages"} {
				perms[key] = true
			}
		}
		p["permissions"] = perms
		err = g.api(ctx, "restrictChatMember", p, nil)
	}
	if err == nil {
		_, err = g.db.Exec("UPDATE members SET dirty=0 WHERE gid=? AND uid=? AND state=?", g.groupID, id, state)
	}
	return err
}
func (g *Guard) decide(ctx context.Context, id int64, state string, rev int64) error {
	if id <= 0 || id == g.cfg.OwnerID || id == g.me.ID {
		return nil
	}
	var old string
	var version int64
	err := g.db.QueryRow("SELECT state,rev FROM members WHERE gid=? AND uid=?", g.groupID, id).Scan(&old, &version)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if rev != 0 && rev != version {
		return g.owner(ctx, "Решение уже изменено.", nil)
	}
	if old == state {
		return g.card(ctx, id)
	}
	m, err := g.member(ctx, id)
	if err != nil {
		return err
	}
	if admin(m.Status) {
		return g.owner(ctx, "Администраторов не ограничиваю.", nil)
	}
	if m.Status == "kicked" && state != "banned" {
		if err = g.tg.UnbanChatMember(ctx, g.groupID, id); err != nil {
			return err
		}
	}
	if state == "banned" || m.Status != "left" && m.Status != "kicked" {
		if err = g.enforce(ctx, id, state); err != nil {
			return err
		}
	}
	m.User.ID = id
	if err = g.savePerson(m.User); err != nil {
		return err
	}
	_, err = g.db.Exec("INSERT INTO members(gid,uid,state) VALUES(?,?,?) ON CONFLICT(gid,uid) DO UPDATE SET state=excluded.state,rev=rev+1,dirty=0", g.groupID, id, state)
	if err != nil {
		return err
	}
	g.event(id, state)
	g.clear(ctx, id)
	g.warn(g.card(ctx, id))
	if state == "trusted" {
		g.dm(ctx, id, "✅ Вы приняты, добро пожаловать!")
		g.warn(g.notice(ctx, id, 0, "approved", "✅ Вы приняты, добро пожаловать!"))
		if err = g.restore(ctx, id); err != nil {
			return err
		}
		return g.card(ctx, id)
	}
	g.dm(ctx, id, "🔒 Вы заблокированы. Пишите @praw2003.")
	return nil
}

func (g *Guard) Tick(ctx context.Context) {
	if g.groupID == 0 {
		for _, child := range g.groups {
			child.Tick(ctx)
		}
		return
	}
	g.expire(ctx)
	if g.mode == "on" {
		var uid int64
		var state string
		if g.db.QueryRow("SELECT uid,state FROM members WHERE gid=? AND dirty=1 AND retry<=unixepoch() LIMIT 1", g.groupID).Scan(&uid, &state) == nil {
			g.exec("UPDATE members SET retry=unixepoch()+60 WHERE gid=? AND uid=?", g.groupID, uid)
			g.warn(g.enforce(ctx, uid, state))
		}
	}
	var uid int64
	if g.db.QueryRow("SELECT uid FROM removed JOIN members USING(gid,uid) WHERE gid=? AND deleted=1 AND (backup>0 OR saved IS NOT NULL) AND restored=0 AND removed.retry<=unixepoch() AND state='trusted' LIMIT 1", g.groupID).Scan(&uid) == nil {
		g.exec("UPDATE removed SET retry=unixepoch()+60 WHERE gid=? AND uid=? AND restored=0", g.groupID, uid)
		g.warn(g.restore(ctx, uid))
	}
}

func (g *Guard) CheckRights(ctx context.Context) {
	if g.groupID == 0 {
		for _, child := range g.groups {
			child.CheckRights(ctx)
		}
		return
	}
	was := g.rights
	if !g.check(ctx) && was {
		g.warn(g.owner(ctx, "⚠️ Потеряны права модерации.", menu()))
	}
}
