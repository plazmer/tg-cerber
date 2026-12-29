package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"tg_block/internal/config"
	"tg_block/internal/guard"
	"tg_block/internal/store"
	"tg_block/internal/telegram"
)

func TestSwitchTransport(t *testing.T) {
	cfg := config.Config{OwnerID: 42, WebhookSecret: "secret", PollTimeout: 30}
	repo, err := store.NewSQLiteRepository(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var endpoint string
	sets := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p guard.M
		json.NewDecoder(r.Body).Decode(&p)
		var out any = true
		switch r.URL.Path {
		case "/getWebhookInfo":
			out = guard.M{"url": endpoint, "allowed_updates": telegram.AllowedUpdates}
		case "/setWebhook":
			endpoint = p["url"].(string)
			sets++
		case "/deleteWebhook":
			if p["drop_pending_updates"] != false {
				t.Error("discarded events")
			}
			endpoint = ""
		case "/getUpdates":
			if p["timeout"] != float64(30) {
				t.Error(p)
			}
			if p["offset"] == float64(0) {
				out = []guard.M{{"update_id": 4}}
			} else {
				if p["offset"] != float64(5) {
					t.Error("wrong offset")
				}
				cancel()
				return
			}
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(guard.M{"ok": true, "result": out})
	}))
	defer srv.Close()
	tr := transport{cfg, repo.DB(), telegram.NewClientWithEndpoint(srv.URL, nil), slog.Default()}
	g, err := guard.New(cfg, tr.db, tr.tg, &telegram.User{}, tr.log)
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"https://example.org/hook", "https://example.org/hook", ""} {
		if err = tr.configure(ctx, url); err != nil {
			t.Fatal(err)
		}
	}
	if sets != 1 || endpoint != "" {
		t.Fatal(sets, endpoint)
	}
	for _, secret := range []string{"", "bad", "secret", "secret"} {
		req := httptest.NewRequest("POST", "/hook", strings.NewReader(`{"update_id":3}`))
		if secret != "" {
			req.Header.Set("X-Telegram-Bot-Api-Secret-Token", secret)
		}
		rec := httptest.NewRecorder()
		tr.handler("/hook").ServeHTTP(rec, req)
		if (secret == "secret" && rec.Code != 200) || (secret != "secret" && rec.Code != 403) {
			t.Fatal(rec.Code)
		}
	}
	if err = tr.next(ctx, g); err != nil {
		t.Fatal(err)
	}
	if _, err = tr.enqueue([]byte(`{"update_id":3}`)); err != nil {
		t.Fatal(err)
	}
	if err = tr.poll(ctx); err != nil {
		t.Fatal(err)
	}
	var total, id int
	if err = tr.db.QueryRow("SELECT count(*),max(id) FROM inbox").Scan(&total, &id); err != nil || total != 1 || id != 4 {
		t.Fatal(err, total, id)
	}
}
