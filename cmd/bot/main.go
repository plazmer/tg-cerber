package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"tg_block/internal/config"
	"tg_block/internal/store"
	"tg_block/internal/telegram"
)

var buildMode = "release"

func logLevel(value string, debug bool) (slog.Level, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "":
		if debug {
			return slog.LevelDebug, nil
		}
		return slog.LevelInfo, nil
	case "DEBUG":
		return slog.LevelDebug, nil
	case "INFO":
		return slog.LevelInfo, nil
	case "WARN":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	default:
		return slog.LevelError, fmt.Errorf("invalid LOG_LEVEL: expected DEBUG, INFO, WARN or ERROR")
	}
}

func main() {
	path, loaded, err := loadDotenv()
	level, levelErr := logLevel(os.Getenv("LOG_LEVEL"), buildMode == "debug")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level, AddSource: level == slog.LevelDebug, ReplaceAttr: redactor(os.Getenv("API_HASH"), os.Getenv("BOT_TOKEN"), os.Getenv("WEBHOOK_SECRET"), os.Getenv("WEBHOOK_URL"))}))
	slog.SetDefault(logger)
	if err != nil {
		logger.Error("cannot load .env", "path", path, "error", err)
		os.Exit(1)
	}
	if levelErr != nil {
		logger.Error("load config", "error", levelErr)
		os.Exit(1)
	}
	logger.Info("dotenv", "path", path, "loaded", loaded)
	logger.Info("bot starting", "build", buildMode, "log_level", level.String())
	if err := run(logger); err != nil {
		logger.Error("bot stopped with error", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	repo, err := store.NewSQLiteRepository(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("init store: %w", err)
	}
	defer func() {
		if err := repo.Close(); err != nil {
			logger.Error("close store failed", "error", err)
		}
	}()

	logger.Debug("sqlite ready")
	logger.Info("Telegram connections", "socks5", cfg.SOCKS != nil)
	tg := telegram.NewClientWithProxy(cfg.BotToken, logger, cfg.SOCKS)
	return serve(rootCtx, cfg, repo.DB(), tg, logger)
}
func redactor(secrets ...string) func([]string, slog.Attr) slog.Attr {
	return func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "token" {
			return slog.Attr{}
		}
		if a.Value.Kind() == slog.KindString || a.Key == "error" {
			v := a.Value.String()
			for _, secret := range secrets {
				if secret = strings.TrimSpace(secret); secret != "" {
					v = strings.ReplaceAll(v, secret, "[hidden]")
				}
			}
			a.Value = slog.StringValue(v)
		}
		return a
	}
}
