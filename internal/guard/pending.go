package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"tg_block/internal/telegram"
)

func (g *Guard) deferMessage(ctx context.Context, m *telegram.Message, ids []int64) error {
	uid, mid := m.From.ID, m.MessageID
	var rows [][]M
	for _, gid := range ids {
		var state string
		if err := g.db.QueryRow("SELECT state FROM members WHERE gid=? AND uid=?", gid, uid).Scan(&state); err != nil {
			return err
		}
		if state == "banned" {
			continue
		}
		group := g.groups[gid]
		text := group.title
		if group.username != "" {
			text += " @" + group.username
		}
		if text == "" {
			text = strconv.FormatInt(gid, 10)
		}
		rows = append(rows, []M{button(text, fmt.Sprintf("pending_dm:%d:%d", mid, gid))})
	}
	if len(rows) == 0 {
		return g.tg.SendMessage(ctx, uid, "Нет доступных групп. Пишите @praw2003.", nil)
	}
	rows = append(rows, []M{button("Отмена", fmt.Sprintf("pending_dm:%d:cancel", mid))})
	saved := m.Saved
	if len(saved) == 0 && m.Text != "" {
		saved, _ = json.Marshal(M{"method": "sendMessage", "text": m.Text})
	}
	if _, err := g.db.Exec("INSERT OR IGNORE INTO pending_dm(uid,mid,saved) VALUES(?,?,?)", uid, mid, saved); err != nil {
		return err
	}
	return g.api(ctx, "sendMessage", M{"chat_id": uid, "text": "К какой группе относится обращение? Сообщение сохранено. Выберите группу, чтобы отправить его администратору.", "reply_parameters": M{"message_id": mid, "allow_sending_without_reply": true}, "reply_markup": keys(rows...)}, nil)
}

// The update queue has a single consumer. Keep each draft until delivery succeeds or the author cancels.
func (g *Guard) resolveMessage(ctx context.Context, c *telegram.CallbackQuery, args []string) error {
	if len(args) != 3 {
		return nil
	}
	mid, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || mid <= 0 {
		return nil
	}
	uid := c.From.ID
	var saved []byte
	err = g.db.QueryRow("SELECT saved FROM pending_dm WHERE uid=? AND mid=?", uid, mid).Scan(&saved)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	result := "Отправка отменена."
	if args[2] != "cancel" {
		gid, e := strconv.ParseInt(args[2], 10, 64)
		child := g.groups[gid]
		if e != nil || child == nil {
			return nil
		}
		var state string
		err = g.db.QueryRow("SELECT state FROM members WHERE gid=? AND uid=?", gid, uid).Scan(&state)
		if err == sql.ErrNoRows || state == "banned" {
			return g.tg.SendMessage(ctx, uid, "Эта группа недоступна. Выберите другую или отмените отправку.", nil)
		}
		if err != nil {
			return err
		}
		err = child.relay(ctx, &telegram.Message{From: &c.From, MessageID: mid, Saved: saved}, state)
		if errors.Is(err, errLimit) {
			return g.tg.SendMessage(ctx, uid, "Лимит обращений исчерпан. Сообщение сохранено. Нажмите кнопку через минуту.", nil)
		}
		if err != nil {
			g.warn(err)
			return g.tg.SendMessage(ctx, uid, "Не удалось подтвердить доставку. Сообщение сохранено, можно повторить выбор.", nil)
		}
		result = child.heading() + "Сообщение отправлено администратору."
		g.warn(g.selectGroup(uid, gid))
	}
	if _, err = g.db.Exec("DELETE FROM pending_dm WHERE uid=? AND mid=?", uid, mid); err != nil {
		return err
	}
	return g.tg.EditMessageText(ctx, uid, c.Message.MessageID, result, telegram.ClearReplyMarkup())
}

func (g *Guard) resendDM(ctx context.Context, saved []byte) (int64, error) {
	var data M
	if err := json.Unmarshal(saved, &data); err != nil {
		return 0, err
	}
	method, _ := data["method"].(string)
	delete(data, "method")
	data["chat_id"] = g.cfg.OwnerID
	var result telegram.Message
	err := g.api(ctx, method, data, &result)
	return result.MessageID, err
}
