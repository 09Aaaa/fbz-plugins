package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

var chinaTZ = time.FixedZone("Asia/Shanghai", 8*3600)

type searcher interface {
	Search(context.Context, aiying.Config, resources.Query) ([]aiying.Candidate, error)
	Status() (aiying.Snapshot, bool)
}

type Service struct {
	db          *store.Store
	search      searcher
	engine      *aiying.Engine
	connections *aiying.GogramConnections
	now         func() time.Time
	logger      *logx.Logger
}

func New(ctx context.Context, db *store.Store, logger *logx.Logger) (*Service, error) {
	state, last, err := db.LoadQuota(ctx)
	if err != nil {
		return nil, err
	}
	connections := &aiying.GogramConnections{}
	engine := aiying.NewEngine(connections.Open)
	engine.RestoreQuota(state, last)
	engine.SetQuotaRecorder(db.SaveQuota)
	engine.SetLogger(logger)
	return &Service{
		db:          db,
		search:      engine,
		engine:      engine,
		connections: connections,
		now:         time.Now,
		logger:      logger,
	}, nil
}

func (s *Service) Close() {
	if s.engine != nil {
		s.engine.Close()
	}
	if s.connections != nil {
		s.connections.Reset()
	}
}

type ActionResponse struct {
	OK        bool   `json:"ok"`
	Data      any    `json:"data,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
	Error     string `json:"error,omitempty"`
}

func okResponse(data any) ActionResponse {
	return ActionResponse{OK: true, Data: data}
}

func errResponse(code, message string) ActionResponse {
	return ActionResponse{OK: false, ErrorCode: code, Error: message}
}

type actionRequest struct {
	Action   string          `json:"action"`
	Actor    actionActor     `json:"actor"`
	Payload  json.RawMessage `json:"payload"`
	DryRun   bool            `json:"dryRun"`
	ReadOnly bool            `json:"readOnly"`
}

type actionActor struct {
	FBZUserID flexString `json:"fbzUserId"`
	UserID    flexString `json:"userId"`
}

func (a actionActor) valid() bool {
	return strings.TrimSpace(string(a.FBZUserID)) != "" || strings.TrimSpace(string(a.UserID)) != ""
}

type Profile struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Points   *int   `json:"points"`
}

type StatusBadge struct {
	Label string `json:"label"`
	Tone  string `json:"tone"`
}

type SharerInfo struct {
	ID        *string `json:"id"`
	Nickname  string  `json:"nickname"`
	AvatarURL *string `json:"avatarUrl"`
}

type SearchItem struct {
	Slug                   string      `json:"slug"`
	Title                  string      `json:"title"`
	PanType                string      `json:"panType"`
	PanLabel               string      `json:"panLabel"`
	PanTone                string      `json:"panTone"`
	SupportedByFbz         bool        `json:"supportedByFbz"`
	SupportedDeliveryModes []string    `json:"supportedDeliveryModes"`
	CanPreviewFiles        bool        `json:"canPreviewFiles"`
	Size                   string      `json:"size"`
	SizeText               string      `json:"sizeText"`
	Tags                   []string    `json:"tags"`
	UnlockPoints           int         `json:"unlockPoints"`
	EffectivePoints        int         `json:"effectivePoints"`
	IsUnlocked             bool        `json:"isUnlocked"`
	PointsLabel            string      `json:"pointsLabel"`
	PointsTone             string      `json:"pointsTone"`
	ValidateStatus         string      `json:"validateStatus"`
	StatusBadge            StatusBadge `json:"statusBadge"`
	Sharer                 SharerInfo  `json:"sharer"`
	Season                 int         `json:"season,omitempty"`
	Episodes               []int       `json:"episodes,omitempty"`
	Through                int         `json:"through,omitempty"`
}

func (s *Service) Handle(ctx context.Context, in fbz.Invocation) (any, error) {
	if in.Handler != "aiying.action" {
		return nil, errors.New("unknown handler")
	}

	var req actionRequest
	if len(in.Payload) == 0 || json.Unmarshal(in.Payload, &req) != nil {
		return errResponse("invalid_argument", "请求载荷格式无效"), nil
	}
	if !req.Actor.valid() {
		return errResponse("unauthorized", "缺少 FBZ 用户标识"), nil
	}

	configValues := in.Config
	if len(configValues) == 0 && in.Host != nil {
		values, err := in.Host.Config(ctx)
		if err != nil {
			return errResponse("configuration_error", "无法读取插件配置"), nil
		}
		configValues = values
	}

	cfg, cfgErr := readConfig(configValues)
	if cfgErr == nil {
		cfgErr = cfg.validate()
	}

	action := strings.TrimSpace(req.Action)
	switch action {
	case "auth_status":
		return s.handleAuthStatus(cfg, cfgErr), nil
	case "me":
		return s.handleMe(cfg, cfgErr), nil
	case "checkin":
		return okResponse(map[string]any{
			"message": "爱影渠道免签到，搜索免费（受月度次数限制）",
		}), nil
	case "auth_start", "auth_poll", "auth_revoke":
		return errResponse("unsupported_action", "爱影插件通过 Telegram StringSession 认证，请在左侧「Telegram 配置」页面填写、更新或清空凭据"), nil
	case "search":
		return s.handleSearch(ctx, in, req, cfg, cfgErr), nil
	case "preview_files":
		return s.handlePreviewFiles(ctx, req.Payload), nil
	case "unlock":
		return s.handleUnlock(ctx, req.Payload), nil
	default:
		return errResponse("unsupported_action", fmt.Sprintf("不支持的资源源操作：%s", action)), nil
	}
}

func (s *Service) buildProfile(cfg config) (Profile, aiying.Snapshot) {
	bot := cfg.botName()
	snap, _ := s.search.Status()
	now := s.now()
	nickname := fmt.Sprintf("爱影 (@%s)", bot)
	if snap.BackoffUntil != nil && snap.BackoffUntil.After(now) {
		untilStr := snap.BackoffUntil.In(chinaTZ).Format("01-02 15:04")
		switch snap.BackoffReason {
		case resources.MonthlyQuotaExhausted:
			nickname = fmt.Sprintf("爱影 (@%s · 本月次数已用尽，%s 恢复)", bot, untilStr)
		case resources.QuotaExhausted:
			nickname = fmt.Sprintf("爱影 (@%s · 配额冷却至 %s)", bot, untilStr)
		case resources.RateLimited:
			nickname = fmt.Sprintf("爱影 (@%s · 限流冷却至 %s)", bot, untilStr)
		}
	}
	return Profile{
		ID:       "aiying-tg",
		Username: "@" + bot,
		Nickname: nickname,
		Points:   snap.Remaining,
	}, snap
}

func (s *Service) handleAuthStatus(cfg config, cfgErr error) ActionResponse {
	if cfgErr != nil {
		return okResponse(map[string]any{
			"bridgeReady": false,
			"connected":   false,
			"bound":       false,
			"status":      "unbound",
			"message":     cfgErr.Error(),
			"profile":     nil,
		})
	}
	profile, snap := s.buildProfile(cfg)
	data := map[string]any{
		"bridgeReady": true,
		"connected":   true,
		"bound":       true,
		"status":      "active",
		"profile":     profile,
	}
	if snap.BackoffUntil != nil && snap.BackoffUntil.After(s.now()) {
		data["backoffReason"] = string(snap.BackoffReason)
		data["backoffUntil"] = snap.BackoffUntil.In(chinaTZ).Format(time.RFC3339)
	}
	return okResponse(data)
}

func (s *Service) handleMe(cfg config, cfgErr error) ActionResponse {
	if cfgErr != nil {
		return errResponse("unauthorized", cfgErr.Error())
	}
	profile, snap := s.buildProfile(cfg)
	data := map[string]any{
		"id":           profile.ID,
		"username":     profile.Username,
		"nickname":     profile.Nickname,
		"points":       profile.Points,
		"queriesToday": snap.Queries,
		"quotaDay":     snap.Day,
	}
	if snap.BackoffUntil != nil && snap.BackoffUntil.After(s.now()) {
		data["backoffReason"] = string(snap.BackoffReason)
		data["backoffUntil"] = snap.BackoffUntil.In(chinaTZ).Format(time.RFC3339)
	}
	return okResponse(data)
}

type searchPayload struct {
	MediaType string  `json:"mediaType"`
	TMDBID    flexInt `json:"tmdbId"`
	Title     string  `json:"title"`
	Year      flexInt `json:"year"`
	Season    flexInt `json:"season"`
	Episodes  []int   `json:"episodes"`
	Limit     flexInt `json:"limit"`
	DryRun    bool    `json:"dryRun"`
	ReadOnly  bool    `json:"readOnly"`
}

func (s *Service) handleSearch(ctx context.Context, in fbz.Invocation, req actionRequest, cfg config, cfgErr error) ActionResponse {
	var payload searchPayload
	if len(req.Payload) > 0 && json.Unmarshal(req.Payload, &payload) != nil {
		return errResponse("invalid_argument", "搜索参数格式无效")
	}
	mediaType := strings.ToLower(strings.TrimSpace(payload.MediaType))
	if (mediaType != "movie" && mediaType != "tv") || payload.TMDBID <= 0 {
		return errResponse("invalid_argument", "mediaType 必须为 movie 或 tv，且 tmdbId 必须为正整数")
	}

	if in.DryRun || in.ReadOnly || req.DryRun || req.ReadOnly || payload.DryRun || payload.ReadOnly {
		return okResponse(map[string]any{
			"dryRun":    true,
			"mediaType": mediaType,
			"tmdbId":    int(payload.TMDBID),
			"total":     0,
			"items":     []SearchItem{},
			"panCounts": map[string]int{},
		})
	}

	if cfgErr != nil {
		return errResponse("unauthorized", cfgErr.Error())
	}

	limit := int(payload.Limit)
	if limit <= 0 {
		limit = 50
	}
	q := resources.Query{
		Title:           strings.TrimSpace(payload.Title),
		MediaType:       mediaType,
		TMDBID:          int(payload.TMDBID),
		Year:            int(payload.Year),
		Season:          int(payload.Season),
		SeasonSpecified: int(payload.Season) > 0,
		Episodes:        payload.Episodes,
		Limit:           limit,
	}

	candidates, err := s.search.Search(ctx, cfg.telegram(), q)
	if err != nil {
		code := resources.Reason(err)
		if code == resources.NoMatch {
			return okResponse(map[string]any{
				"mediaType": mediaType,
				"tmdbId":    int(payload.TMDBID),
				"total":     0,
				"items":     []SearchItem{},
				"panCounts": map[string]int{},
			})
		}
		return s.mapSearchError(code)
	}

	now := s.now()
	expiresAt := now.Add(store.DefaultCacheTTL)
	botHandle := "@" + cfg.botName()

	type scoredItem struct {
		item  SearchItem
		score int
	}
	scored := make([]scoredItem, 0, len(candidates))
	cached := make([]store.CachedResource, 0, len(candidates))
	panCounts := map[string]int{}

	for _, c := range candidates {
		meta := panMetaForKind(c.Kind)
		slug := makeSlug(mediaType, int(payload.TMDBID), c)
		fullURL := buildFullURL(meta.PanType, c.URL, c.Password)
		tags := extractTags(c, mediaType)
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = fmt.Sprintf("爱影资源 #%d", int(payload.TMDBID))
		}
		sizeText := strings.TrimSpace(c.Size)

		item := SearchItem{
			Slug:                   slug,
			Title:                  title,
			PanType:                meta.PanType,
			PanLabel:               meta.PanLabel,
			PanTone:                meta.PanTone,
			SupportedByFbz:         meta.SupportedByFbz,
			SupportedDeliveryModes: meta.SupportedDeliveryModes,
			CanPreviewFiles:        meta.CanPreviewFiles,
			Size:                   sizeText,
			SizeText:               sizeText,
			Tags:                   tags,
			UnlockPoints:           0,
			EffectivePoints:        0,
			IsUnlocked:             true,
			PointsLabel:            "免费 · 0 积分",
			PointsTone:             "success",
			ValidateStatus:         "valid",
			StatusBadge: StatusBadge{
				Label: "有效",
				Tone:  "success",
			},
			Sharer: SharerInfo{
				ID:        nil,
				Nickname:  botHandle,
				AvatarURL: nil,
			},
			Season:   c.Season,
			Episodes: c.Episodes,
			Through:  c.Through,
		}

		scored = append(scored, scoredItem{
			item:  item,
			score: scoreItem(meta.PanType, tags),
		})
		panCounts[meta.PanType]++

		cached = append(cached, store.CachedResource{
			Slug:       slug,
			Kind:       c.Kind,
			PanType:    meta.PanType,
			URL:        c.URL,
			AccessCode: c.Password,
			FullURL:    fullURL,
			Title:      title,
			SizeText:   sizeText,
			MediaType:  mediaType,
			TMDBID:     int(payload.TMDBID),
			RawText:    c.RawText,
			CreatedAt:  now,
			ExpiresAt:  expiresAt,
		})
	}

	// Stable descending sort: ties preserve original @ayclub_bot ordering.
	slices.SortStableFunc(scored, func(a, b scoredItem) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})

	items := make([]SearchItem, len(scored))
	for i, sItem := range scored {
		items[i] = sItem.item
	}

	if len(cached) > 0 {
		if err := s.db.PutResources(ctx, cached, now); err != nil {
			return errResponse("internal_error", "保存资源缓存失败")
		}
	}

	return okResponse(map[string]any{
		"mediaType": mediaType,
		"tmdbId":    int(payload.TMDBID),
		"total":     len(items),
		"items":     items,
		"panCounts": panCounts,
	})
}

func (s *Service) mapSearchError(code resources.Code) ActionResponse {
	snap, _ := s.search.Status()
	untilHint := ""
	if snap.BackoffUntil != nil && snap.BackoffUntil.After(s.now()) {
		untilHint = fmt.Sprintf("（预计恢复时间：%s 北京时间）", snap.BackoffUntil.In(chinaTZ).Format("2006-01-02 15:04"))
	}
	switch code {
	case resources.MonthlyQuotaExhausted:
		return errResponse("rate_limited", "爱影本月搜索次数已用尽"+untilHint)
	case resources.QuotaExhausted:
		return errResponse("rate_limited", "爱影搜索配额已达上限，请稍后再试"+untilHint)
	case resources.RateLimited:
		return errResponse("rate_limited", "爱影搜索触发限流保护，请稍后再试"+untilHint)
	case resources.Unauthorized:
		return errResponse("unauthorized", "Telegram 会话已失效或未授权，请在「Telegram 配置」重新导入 StringSession")
	case resources.Timeout:
		return errResponse("timeout", "爱影 Telegram 搜索超时，请检查代理或稍后重试")
	case resources.Disabled:
		return errResponse("disabled", "爱影搜索当前已禁用")
	default:
		return errResponse("search_failed", "爱影搜索失败，请稍后重试")
	}
}

type previewPayload struct {
	Slug            string `json:"slug"`
	ResourceSlug    string `json:"resourceSlug"`
	MissingEpisodes []int  `json:"missingEpisodes"`
}

func (s *Service) handlePreviewFiles(ctx context.Context, raw json.RawMessage) ActionResponse {
	var payload previewPayload
	if len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return errResponse("invalid_argument", "预览参数格式无效")
	}
	slug := strings.TrimSpace(payload.Slug)
	if slug == "" {
		slug = strings.TrimSpace(payload.ResourceSlug)
	}
	if slug == "" {
		return errResponse("invalid_argument", "缺少资源标识 slug")
	}

	res, found, err := s.db.GetResource(ctx, slug, s.now())
	if err != nil {
		return errResponse("internal_error", "读取资源缓存失败")
	}
	if !found {
		return errResponse("not_found", "资源缓存已过期，请重新搜索")
	}
	if res.PanType != "ed2k" {
		return errResponse("preview_unsupported", "请直接选择转存或免转存分享，由 FBZ 115 适配器自动拆包缺失集")
	}

	return okResponse(previewED2K(res.Slug, res.URL, payload.MissingEpisodes))
}

type unlockPayload struct {
	Slug         string `json:"slug"`
	ResourceSlug string `json:"resourceSlug"`
}

func (s *Service) handleUnlock(ctx context.Context, raw json.RawMessage) ActionResponse {
	var payload unlockPayload
	if len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return errResponse("invalid_argument", "解锁参数格式无效")
	}
	slug := strings.TrimSpace(payload.Slug)
	if slug == "" {
		slug = strings.TrimSpace(payload.ResourceSlug)
	}
	if slug == "" {
		return errResponse("invalid_argument", "缺少资源标识 slug")
	}

	res, found, err := s.db.GetResource(ctx, slug, s.now())
	if err != nil {
		return errResponse("internal_error", "读取资源缓存失败")
	}
	if !found {
		return errResponse("not_found", "资源缓存已过期，请重新搜索")
	}

	fullURL := buildFullURL(res.PanType, res.URL, res.AccessCode)
	if fullURL == "" {
		fullURL = res.FullURL
	}
	return okResponse(map[string]any{
		"url":          res.URL,
		"accessCode":   res.AccessCode,
		"fullUrl":      fullURL,
		"alreadyOwned": true,
		"pointsCost":   0,
	})
}
