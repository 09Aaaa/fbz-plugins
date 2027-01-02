package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dev.09a.aiying/internal/aiying"
)

const (
	maxSearchTimeout  = 23 * time.Second
	syncBudgetReserve = 3 * time.Second
)

type flexInt int

func (f *flexInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		v, err := strconv.Atoi(s)
		if err != nil {
			return err
		}
		*f = flexInt(v)
		return nil
	}
	var v int
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	*f = flexInt(v)
	return nil
}

type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = flexString(strings.TrimSpace(s))
		return nil
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&num); err != nil {
		return err
	}
	*f = flexString(strings.TrimSpace(num.String()))
	return nil
}

type config struct {
	AppID               flexInt `json:"tg_api_id"`
	AppHash             string  `json:"tg_api_hash"`
	Session             string  `json:"tg_session_string"`
	Bot                 string  `json:"bot_username"`
	TGProxy             string  `json:"tg_proxy_url"`
	HostProxy           string  `json:"_proxyUrl"`
	SearchTimeout       flexInt `json:"search_timeout_seconds"`
	MaxPages            flexInt `json:"max_pages"`
	MinInterval         flexInt `json:"min_interval_seconds"`
	EnableMagnet        bool    `json:"enable_magnet"`
	SearchCacheTTLHours flexInt `json:"search_cache_ttl_hours"`
	EmptyCacheTTLHours  flexInt `json:"empty_cache_ttl_hours"`
}

func hasRequiredInlineConfig(values map[string]json.RawMessage) bool {
	if len(values) == 0 {
		return false
	}
	c, err := readConfig(values)
	if err != nil {
		return false
	}
	return c.AppID > 0 && strings.TrimSpace(c.AppHash) != "" && strings.TrimSpace(c.Session) != ""
}

func readConfig(values map[string]json.RawMessage) (config, error) {
	c := config{
		Bot:                 "ayclub_bot",
		SearchTimeout:       24,
		MaxPages:            3,
		MinInterval:         5,
		EnableMagnet:        true,
		SearchCacheTTLHours: 24,
		EmptyCacheTTLHours:  72,
	}
	if len(values) == 0 {
		return c, nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, errors.New("爱影参数类型无效")
	}
	return c, nil
}

func (c *config) botName() string {
	name := strings.TrimPrefix(strings.TrimSpace(c.Bot), "@")
	if name == "" {
		return "ayclub_bot"
	}
	return name
}

func (c *config) validate() error {
	c.AppHash = strings.TrimSpace(c.AppHash)
	c.Session = strings.TrimSpace(c.Session)
	c.Bot = c.botName()
	if c.AppID <= 0 || int64(c.AppID) > 1<<31-1 || c.AppHash == "" || c.AppHash == "****" || c.Session == "" || c.Session == "****" {
		return errors.New("请先在「Telegram 配置」填写有效的 Telegram API ID、API Hash 与 StringSession")
	}
	session, err := aiying.NormalizeStringSession(c.Session, int32(c.AppID))
	if err != nil {
		return errors.New("Telegram StringSession 无效，请填写 Telethon (1...) 或 Gogram (1BvX...) 格式")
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
		return errors.New("Telegram 代理无效，仅支持 HTTP、SOCKS5 或 direct")
	}
	for _, v := range []struct {
		key             string
		value, min, max int
	}{
		{"search_timeout_seconds", int(c.SearchTimeout), 5, 27},
		{"max_pages", int(c.MaxPages), 1, 10},
		{"min_interval_seconds", int(c.MinInterval), 1, 60},
		{"search_cache_ttl_hours", int(c.SearchCacheTTLHours), 0, 168},
		{"empty_cache_ttl_hours", int(c.EmptyCacheTTLHours), 0, 336},
	} {
		if v.value < v.min || v.value > v.max {
			return fmt.Errorf("%s 必须在 %d 至 %d 之间", v.key, v.min, v.max)
		}
	}
	return nil
}

func (c config) telegram(ctx context.Context) (aiying.Config, error) {
	timeoutSec := int(c.SearchTimeout)
	if timeoutSec <= 0 {
		timeoutSec = 23
	}
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout > maxSearchTimeout {
		timeout = maxSearchTimeout
	}
	// Reject callers whose own HTTP budget is already <= syncBudgetReserve,
	// but do NOT trim the shared singleflight tgCfg.Timeout down to a single
	// short-deadline initiator; live waiter deadlines are enforced dynamically.
	if deadline, ok := ctx.Deadline(); ok {
		if time.Until(deadline) <= syncBudgetReserve {
			return aiying.Config{}, context.DeadlineExceeded
		}
	}
	return aiying.Config{
		Enabled:      true,
		AppID:        int32(c.AppID),
		AppHash:      c.AppHash,
		Session:      c.Session,
		Proxy:        c.TGProxy,
		Bot:          c.botName(),
		Timeout:      timeout,
		MinInterval:  time.Duration(c.MinInterval) * time.Second,
		MaxPages:     int(c.MaxPages),
		AllowPack:    true,
		EnableMagnet: c.EnableMagnet,
	}, nil
}
