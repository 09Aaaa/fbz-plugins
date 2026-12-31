package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/cloud115"
)

type config struct {
	AppID         int32  `json:"tg_api_id"`
	AppHash       string `json:"tg_api_hash"`
	Session       string `json:"tg_session_string"`
	Bot           string `json:"bot_username"`
	TGProxy       string `json:"tg_proxy_url"`
	HostProxy     string `json:"_proxyUrl"`
	SearchTimeout int    `json:"search_timeout_seconds"`
	MaxPages      int    `json:"max_pages"`
	MinInterval   int    `json:"min_interval_seconds"`
	Cookie        string `json:"cloud115_cookie"`
	Target        string `json:"cloud115_target_cid"`
	OfflineTarget string `json:"cloud115_offline_cid"`
	Category      bool   `json:"cloud115_create_category_dir"`
	Anchor        bool   `json:"cloud115_create_tmdb_anchor_dir"`
	Filter        bool   `json:"cloud115_enable_episode_filter"`
	ED2K          bool   `json:"cloud115_enable_ed2k_offline"`
	Magnet        bool   `json:"cloud115_enable_magnet_offline"`
	OfflineDryRun bool   `json:"cloud115_offline_dry_run"`
	CloudProxy    string `json:"cloud115_proxy_url"`
	AutoDispatch  bool   `json:"auto_dispatch"`
	AllowPack     bool   `json:"allow_whole_season_for_partial"`
	MissingHook   bool   `json:"enable_missing_hook"`
	Sweep         bool   `json:"enable_scheduled_sweep"`
	Waiting       int    `json:"waiting_cooldown_hours"`
	Airing        int    `json:"airing_backoff_hours"`
	Ended         int    `json:"ended_backoff_hours"`
	MaxRetries    int    `json:"max_retries"`
	NotifyChannel string `json:"notify_channel"`
	NotifySuccess bool   `json:"notify_on_success"`
	Fallback      bool   `json:"fbz_fallback_enabled"`
	FallbackURL   string `json:"fbz_api_base_url"`
	FallbackToken string `json:"fbz_admin_api_token"`
}

var cidPattern = regexp.MustCompile(`^[0-9]{1,32}$`)

func readConfig(values map[string]json.RawMessage) (config, error) {
	c := config{Bot: "ayclub_bot", SearchTimeout: 25, MaxPages: 3, MinInterval: 5, Anchor: true, Filter: true,
		ED2K: true, Magnet: true, AllowPack: true, MissingHook: true, Sweep: true,
		Waiting: 6, Airing: 12, Ended: 72, MaxRetries: 2, NotifyChannel: "ops", NotifySuccess: true}
	raw, err := json.Marshal(values)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, errors.New("爱影参数类型无效")
	}
	return c, nil
}

func (c *config) validate() error {
	c.AppHash, c.Session, c.Cookie = strings.TrimSpace(c.AppHash), strings.TrimSpace(c.Session), strings.TrimSpace(c.Cookie)
	c.Target, c.OfflineTarget = strings.TrimSpace(c.Target), strings.TrimSpace(c.OfflineTarget)
	if c.AppID <= 0 || c.AppHash == "" || c.AppHash == "****" || !cloud115.ValidCookie(c.Cookie) || c.Cookie == "****" ||
		!cidPattern.MatchString(c.Target) || (c.OfflineTarget != "" && !cidPattern.MatchString(c.OfflineTarget)) {
		return errors.New("请填写有效的 Telegram API ID、API Hash、会话、115 Cookie 与目标目录 CID")
	}
	session, err := aiying.ImportString(c.Session, c.AppID)
	if err != nil {
		return errors.New("Telegram StringSession 无效")
	}
	c.Session = session
	if !aiying.ValidateBot(c.Bot) {
		return errors.New("爱影 Bot 用户名无效")
	}
	c.TGProxy = strings.TrimSpace(c.TGProxy)
	if c.TGProxy == "" {
		c.TGProxy = strings.TrimSpace(c.HostProxy)
	}
	if !aiying.ValidateProxy(c.TGProxy) {
		return errors.New("Telegram 代理无效")
	}
	c.CloudProxy = strings.TrimSpace(c.CloudProxy)
	if c.CloudProxy != "" {
		u, err := url.Parse(c.CloudProxy)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("115 代理无效")
		}
	}
	for _, v := range []struct {
		key             string
		value, min, max int
	}{
		{"search_timeout_seconds", c.SearchTimeout, 5, 180}, {"max_pages", c.MaxPages, 1, 20},
		{"min_interval_seconds", c.MinInterval, 1, 300}, {"waiting_cooldown_hours", c.Waiting, 1, 24 * 365},
		{"airing_backoff_hours", c.Airing, 1, 24 * 365}, {"ended_backoff_hours", c.Ended, 1, 24 * 365},
		{"max_retries", c.MaxRetries, 0, 100},
	} {
		if v.value < v.min || v.value > v.max {
			return fmt.Errorf("%s 必须在 %d 至 %d 之间", v.key, v.min, v.max)
		}
	}
	return nil
}

func (c config) telegram(timeout time.Duration) aiying.Config {
	return aiying.Config{Enabled: true, AppID: c.AppID, AppHash: c.AppHash, Session: c.Session, Proxy: c.TGProxy, Bot: c.Bot,
		Timeout: timeout, MinInterval: time.Duration(c.MinInterval) * time.Second, MaxPages: c.MaxPages,
		AllowPack: c.AllowPack, EnableMagnet: c.Magnet}
}

func (c config) waitingUntil(now time.Time) time.Time {
	return now.Add(time.Duration(c.Waiting) * time.Hour)
}
