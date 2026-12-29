package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"

	"slices"

	"tg_block/internal/config"
	"tg_block/internal/guard"
	"tg_block/internal/telegram"
	"time"
)

type transport struct {
	cfg config.Config
	db  *sql.DB
	tg  *telegram.Client
	log *slog.Logger
}

func serve(ctx context.Context, cfg config.Config, db *sql.DB, tg *telegram.Client, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := transport{cfg, db, tg, log}
	var me *telegram.User
	if err := t.retry(ctx, func() error { var e error; me, e = tg.GetMe(ctx); return e }); err != nil {
		return err
	}
	g, err := guard.New(cfg, db, tg, me, log)
	if err != nil {
		return err
	}
	log.Info("authorized", "bot_id", me.ID, "mode", cfg.Mode)
	var endpoint string
	done := make(chan error, 1)
	if cfg.Mode == "webhook" {
		endpoint = cfg.WebhookURL
		listener, err := net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			return err
		}
		srv := http.Server{Handler: t.handler(cfg.WebhookPath), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second}
		defer srv.Close()
		go func() { done <- srv.Serve(listener); cancel() }()
		log.Info("webhook listening", "addr", cfg.ListenAddr)
	}
	if err = t.retry(ctx, func() error { return t.configure(ctx, endpoint) }); err != nil {
		return err
	}
	if cfg.Mode == "polling" {
		go func() { done <- t.poll(ctx); cancel() }()
	}
	g.Start(ctx)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	maintenance := time.NewTicker(time.Minute)
	defer maintenance.Stop()
	idle := time.NewTicker(150 * time.Millisecond)
	defer idle.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			select {
			case err := <-done:
				return err
			default:
				return nil
			}
		case <-tick.C:
			g.Tick(ctx)
		case <-maintenance.C:
			g.CheckRights(ctx)
			_, err = db.Exec("DELETE FROM processed_updates WHERE created_at<datetime('now','-7 days')")
			if err != nil {
				return err
			}
		case <-idle.C:
			if err = t.next(ctx, g); err != nil {
				return err
			}
		}
	}
}
func (t transport) retry(ctx context.Context, fn func() error) error {
	for d := time.Second; ; d = min(time.Minute, d*2) {
		err := fn()
		if err == nil || telegram.IsAuthError(err) {
			return err
		}
		t.log.Warn("transport setup failed", "error", err, "wait", d.String())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
}

func (t transport) configure(ctx context.Context, endpoint string) error {
	var info struct {
		URL     string
		Allowed []string `json:"allowed_updates"`
	}
	fetch := func() error { return t.tg.Call(ctx, "getWebhookInfo", guard.M{}, &info) }
	if err := fetch(); err != nil {
		return err
	}
	if endpoint == "" {
		if info.URL == "" {
			return nil
		}
		return t.tg.Call(ctx, "deleteWebhook", guard.M{"drop_pending_updates": false}, nil)
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint+"\x00"+t.cfg.WebhookSecret)))
	var old string
	if err := t.db.QueryRow("SELECT url_hash FROM hook_config LIMIT 1").Scan(&old); err != nil && err != sql.ErrNoRows {
		return err
	}
	matches := func() bool {
		if info.URL != endpoint || len(info.Allowed) != len(telegram.AllowedUpdates) {
			return false
		}
		for _, a := range telegram.AllowedUpdates {
			if !slices.Contains(info.Allowed, a) {
				return false
			}
		}
		return true
	}
	if matches() && old == fingerprint {
		t.log.Info("webhook unchanged")
		return nil
	}
	if err := t.tg.SetWebhook(ctx, endpoint, t.cfg.WebhookSecret); err != nil {
		return err
	}
	if err := fetch(); err != nil {
		return err
	}
	if !matches() {
		return errors.New("webhook verification failed")
	}
	_, err := t.db.Exec("INSERT OR REPLACE INTO hook_config(rowid,url_hash) VALUES(1,?)", fingerprint)
	t.log.Info("webhook registered")
	return err
}
func (t transport) handler(path string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			w.WriteHeader(404)
			return
		}
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		values := r.Header.Values("X-Telegram-Bot-Api-Secret-Token")
		if len(values) != 1 || t.cfg.WebhookSecret == "" || subtle.ConstantTimeCompare([]byte(values[0]), []byte(t.cfg.WebhookSecret)) != 1 {
			w.WriteHeader(403)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			w.WriteHeader(400)
			return
		}
		if _, err = t.enqueue(body); err != nil {
			t.log.Warn("webhook rejected", "error", err)
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(200)
	})
}
func (t transport) enqueue(raw []byte) (int64, error) {
	var u telegram.Update
	if json.Unmarshal(raw, &u) != nil || u.UpdateID <= 0 {
		return 0, errors.New("invalid Telegram update")
	}
	_, err := t.db.Exec("INSERT OR IGNORE INTO inbox(id,body) SELECT ?,? WHERE NOT EXISTS(SELECT 1 FROM processed_updates WHERE update_id=?)", u.UpdateID, raw, u.UpdateID)
	t.log.Debug("update queued", "update_id", u.UpdateID, "bytes", len(raw))
	return u.UpdateID, err
}
func (t transport) poll(ctx context.Context) error {
	var offset int64
	for ctx.Err() == nil {
		var batch []json.RawMessage
		err := t.tg.Call(ctx, "getUpdates", guard.M{"offset": offset, "timeout": t.cfg.PollTimeout, "allowed_updates": telegram.AllowedUpdates}, &batch)
		if err != nil {
			var api *telegram.APIError
			if telegram.IsAuthError(err) || errors.As(err, &api) && api.Code() == 409 {
				return fmt.Errorf("polling stopped, check token and other instances: %w", err)
			}
			t.log.Warn("polling failed", "error", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(3 * time.Second):
			}
			continue
		}
		for _, raw := range batch {
			id, err := t.enqueue(raw)
			if err != nil {
				return err
			}
			offset = id + 1
		}
	}
	return nil
}
func (t transport) next(ctx context.Context, g *guard.Guard) error {
	var body []byte
	var attempts int
	err := t.db.QueryRow("SELECT body,attempts FROM inbox WHERE attempts<5 AND due<=unixepoch() ORDER BY id LIMIT 1").Scan(&body, &attempts)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var u telegram.Update
	if err = json.Unmarshal(body, &u); err != nil {
		return err
	}
	start := time.Now()
	log := t.log.With("update_id", u.UpdateID, "attempt", attempts+1)
	log.Debug("handling", "message", u.Message != nil, "callback", u.CallbackQuery != nil, "member", u.ChatMember != nil)
	op, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	err = g.Handle(op, u)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		log.Error("update failed", "error", err)
		if attempts == 0 {
			_ = t.tg.SendMessage(ctx, t.cfg.OwnerID, fmt.Sprintf("⚠️ Ошибка обработки события %d. Проверьте журнал.", u.UpdateID), nil)
		}
		// Replaying an owner command after a newer decision could undo it.
		if u.CallbackQuery != nil || (u.Message != nil && u.Message.Chat.Type == "private") || attempts >= 4 {
			_, err = t.db.Exec("UPDATE inbox SET attempts=5 WHERE id=?", u.UpdateID)
			return err
		}
		if attempts < 4 {
			_, err = t.db.Exec("UPDATE inbox SET attempts=attempts+1,due=unixepoch()+? WHERE id=?", 5<<attempts, u.UpdateID)
			return err
		}
	}
	tx, err := t.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT OR IGNORE INTO processed_updates(update_id) VALUES(?)", u.UpdateID); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM inbox WHERE id=?", u.UpdateID); err != nil {
		return err
	}
	log.Debug("update finished", "elapsed", time.Since(start).String())
	return tx.Commit()
}
