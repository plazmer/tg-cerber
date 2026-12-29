package guard

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	botapi "tg_block/internal/telegram"
)

func (g *Guard) participants(ctx context.Context, username string) (map[int64]botapi.User, error) {
	ids := map[int64]botapi.User{}
	if g.cfg.APIID == 0 || g.cfg.APIHash == "" || username == "" {
		return nil, errors.New("для /sync нужны API_ID, API_HASH и публичное имя группы")
	}
	opts := telegram.Options{NoUpdates: true, SessionStorage: g.session}
	if g.cfg.SOCKS != nil {
		opts.Resolver = dcs.Plain(dcs.PlainOptions{Dial: g.cfg.SOCKS.DialContext})
	}
	c := telegram.NewClient(g.cfg.APIID, g.cfg.APIHash, opts)
	err := c.Run(ctx, func(ctx context.Context) error {
		status, err := c.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			if _, err = c.Auth().Bot(ctx, g.cfg.BotToken); err != nil {
				return err
			}
		}
		api := c.API()
		peer, err := api.ContactsResolveUsername(ctx, username)
		if err != nil {
			return err
		}
		var channel *tg.InputChannel
		for _, raw := range peer.Chats {
			if ch, ok := raw.(*tg.Channel); ok && -1000000000000-ch.ID == g.groupID {
				channel = &tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}
			}
		}
		if channel == nil {
			return errors.New("MTProto group ID mismatch")
		}
		for offset := 0; ; {
			result, err := api.ChannelsGetParticipants(ctx, &tg.ChannelsGetParticipantsRequest{Channel: channel, Filter: &tg.ChannelParticipantsRecent{}, Offset: offset, Limit: 200})
			if err != nil {
				return err
			}
			page, ok := result.(*tg.ChannelsChannelParticipants)
			if !ok {
				return errors.New("unexpected participants response")
			}
			before := len(ids)
			collectPage(ids, page)
			offset += len(page.Participants)
			g.log.Debug("participants page", "offset", offset, "unique", len(ids), "total", page.Count)
			if len(ids) == before || offset >= page.Count {
				break
			}
		}
		return nil
	})
	if err == nil {
		err = ctx.Err()
	}
	return ids, err
}

func (g *Guard) syncMembers(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var chat struct{ Username string }
	if err := g.api(ctx, "getChat", M{"chat_id": g.groupID}, &chat); err != nil {
		return err
	}
	ids, err := g.participants(ctx, chat.Username)
	if err != nil {
		g.log.Error("MTProto sync", "error", err)
		return g.owner(ctx, "Ошибка MTProto. Проверьте API_ID, API_HASH, публичное имя и права бота. См. журнал.", nil)
	}
	var count int
	if err = g.api(ctx, "getChatMemberCount", M{"chat_id": g.groupID}, &count); err != nil {
		return err
	}
	if count == 0 || len(ids) != count {
		return g.owner(ctx, fmt.Sprintf("Состав неполный (%d из %d). База не изменена.", len(ids), count), nil)
	}
	return g.stageMembers(ctx, ids)
}
func (g *Guard) stageMembers(ctx context.Context, ids map[int64]botapi.User) error {
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM candidates WHERE gid=?", g.groupID); err != nil {
		return err
	}
	nonce := time.Now().UnixNano()
	var updated int64
	for id, u := range ids {
		r, e := tx.Exec(profileSQL, id, u.FirstName, u.LastName, u.Username, label(u))
		if e != nil {
			return e
		}
		changed, _ := r.RowsAffected()
		if label(u) != "" {
			updated += changed
		}
		if _, err = tx.Exec("INSERT INTO candidates(gid,id,nonce) SELECT ?,?,? WHERE NOT EXISTS(SELECT 1 FROM members WHERE gid=? AND uid=?)", g.groupID, id, nonce, g.groupID, id); err != nil {
			return err
		}
	}
	var n int
	if err = tx.QueryRow("SELECT count(*) FROM candidates WHERE gid=?", g.groupID).Scan(&n); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if n == 0 {
		return g.owner(ctx, fmt.Sprintf("Все участники уже известны. Обновлено имён: %d.", updated), nil)
	}
	return g.owner(ctx, fmt.Sprintf("Получено %d участников. Обновлено имён: %d. Добавить в доверенные %d новых ID? Существующие решения сохранятся.", len(ids), updated, n), keys([]M{button("Подтвердить", fmt.Sprintf("sync:%d", nonce))}))
}

func (g *Guard) confirm(ctx context.Context, n int64) error {
	if time.Since(time.Unix(0, n)) > 10*time.Minute {
		return g.owner(ctx, "Список устарел. Повторите /sync.", nil)
	}
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.Exec("INSERT OR IGNORE INTO members(gid,uid,state) SELECT gid,id,'trusted' FROM candidates WHERE gid=? AND nonce=?", g.groupID, n)
	if err != nil {
		return err
	}
	added, _ := r.RowsAffected()
	if _, err = tx.Exec("DELETE FROM candidates WHERE gid=? AND nonce=?", g.groupID, n); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return g.owner(ctx, fmt.Sprintf("Добавлено доверенных ID: %d. Режим не изменён.", added), menu())
}

func collectPage(ids map[int64]botapi.User, page *tg.ChannelsChannelParticipants) {
	for _, raw := range page.Participants {
		if p, ok := raw.(interface{ GetUserID() int64 }); ok {
			if _, exists := ids[p.GetUserID()]; !exists {
				ids[p.GetUserID()] = botapi.User{}
			}
		}
		if p, ok := raw.(*tg.ChannelParticipantBanned); ok && !p.Left {
			if u, ok := p.Peer.(*tg.PeerUser); ok {
				if _, exists := ids[u.UserID]; !exists {
					ids[u.UserID] = botapi.User{}
				}
			}
		}
	}
	for _, raw := range page.Users {
		u, ok := raw.(*tg.User)
		if !ok {
			continue
		}
		if _, member := ids[u.ID]; !member {
			continue
		}
		name := botapi.User{ID: u.ID, FirstName: u.FirstName, LastName: u.LastName, Username: u.Username}
		if label(name) != "" {
			ids[u.ID] = name
		}
	}
}
