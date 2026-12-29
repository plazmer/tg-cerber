package config

import (
	"fmt"
	"golang.org/x/net/proxy"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const DefaultGroupTimeout = 30 * time.Minute

type Config struct {
	GroupTimeout  time.Duration
	SOCKS         proxy.ContextDialer
	Mode          string
	PollTimeout   int
	APIID         int
	APIHash       string
	BotToken      string
	OwnerID       int64
	WebhookSecret string
	WebhookURL    string
	WebhookPath   string
	ListenAddr    string
	DBPath        string
}

func Load() (Config, error) {
	botToken, err := required("BOT_TOKEN")
	if err != nil {
		return Config{}, err
	}
	ownerValue, err := required("OWNER_ID")
	if err != nil {
		return Config{}, err
	}
	mode := "polling"
	endpoint := optional("WEBHOOK_URL", "")
	path := ""
	secret := ""
	poll := 30
	if endpoint != "" {
		mode = "webhook"
		u, e := url.Parse(endpoint)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return Config{}, fmt.Errorf("WEBHOOK_URL must be an absolute HTTPS URL without credentials or fragment")
		}
		path = u.Path
		if path == "" {
			path = "/"
		}
		secret = optional("WEBHOOK_SECRET", "")
		if !regexp.MustCompile("^[A-Za-z0-9_-]{1,256}$").MatchString(secret) {
			return Config{}, fmt.Errorf("WEBHOOK_SECRET must contain 1..256 letters, digits, underscores or hyphens")
		}
	} else {
		poll, err = strconv.Atoi(optional("POLLING_TIMEOUT", "30"))
		if err != nil || poll < 1 || poll > 90 {
			return Config{}, fmt.Errorf("POLLING_TIMEOUT must be 1..90")
		}
	}
	api, err := strconv.Atoi(optional("API_ID", "0"))
	if err != nil || api < 0 {
		return Config{}, fmt.Errorf("invalid API_ID")
	}
	ownerID, err := strconv.ParseInt(ownerValue, 10, 64)
	if err != nil {
		return Config{}, fmt.Errorf("parse OWNER_ID: %w", err)
	}

	if ownerID <= 0 {
		return Config{}, fmt.Errorf("invalid OWNER_ID")
	}
	timeout, err := time.ParseDuration(optional("GROUP_CONTEXT_TIMEOUT", "30m"))
	if err != nil || timeout <= 0 {
		return Config{}, fmt.Errorf("GROUP_CONTEXT_TIMEOUT must be a positive duration such as 30m")
	}
	cfg := Config{GroupTimeout: timeout, Mode: mode, PollTimeout: poll, APIID: api, APIHash: optional("API_HASH", ""),
		BotToken:      botToken,
		OwnerID:       ownerID,
		WebhookSecret: secret, WebhookURL: endpoint,
		WebhookPath: path,
		ListenAddr:  optional("LISTEN_ADDR", ":8080"),
		DBPath:      optional("DB_PATH", "bot.db"),
	}

	cfg.SOCKS, err = proxyFromEnv()
	return cfg, err
}

func required(name string) (string, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", fmt.Errorf("env %s is required", name)
	}
	return value, nil
}

func optional(name string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	return value
}

func proxyFromEnv() (proxy.ContextDialer, error) {
	for _, key := range []string{"SOCKS5_PROXY", "ALL_PROXY", "HTTPS_PROXY", "HTTP_PROXY"} {
		raw := optional(key, optional(strings.ToLower(key), ""))
		if raw == "" {
			continue
		}
		invalid := fmt.Errorf("%s: expected socks5://[user:password@]host:port", key)
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return nil, invalid
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, invalid
		}
		var auth *proxy.Auth
		if u.User != nil {
			user := u.User.Username()
			pass, ok := u.User.Password()
			if !ok || len(user) == 0 || len(user) > 255 || len(pass) == 0 || len(pass) > 255 {
				return nil, invalid
			}
			auth = &proxy.Auth{User: user, Password: pass}
		}
		dial, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: 15 * time.Second})
		if err != nil {
			return nil, invalid
		}
		d, ok := dial.(proxy.ContextDialer)
		if !ok {
			return nil, fmt.Errorf("SOCKS5 context dialing unavailable")
		}
		return d, nil
	}
	return nil, nil
}
