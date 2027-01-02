package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/share115"
	"dev.09a.aiying/internal/store"
)

const (
	previewValidCacheTTL   = 30 * time.Minute
	previewInvalidCacheTTL = 60 * time.Minute
)

var chinaTZ = time.FixedZone("Asia/Shanghai", 8*3600)

type searcher interface {
	Search(context.Context, aiying.Config, resources.Query) (aiying.SearchResult, error)
	Status() (aiying.Snapshot, bool)
}

type share115Snapshotter interface {
	Snapshot(ctx context.Context, shareCode, receiveCode string) (share115.Snapshot, error)
}

type Service struct {
	db           *store.Store
	search       searcher
	engine       *aiying.Engine
	connections  *aiying.GogramConnections
	share115     share115Snapshotter
	flights      searchFlightGroup
	beforeFlight func()
	now          func() time.Time
	logger       *logx.Logger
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
		share115:    share115.NewClient(),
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
	ID             string  `json:"id"`
	Username       string  `json:"username"`
	Nickname       string  `json:"nickname"`
	AvatarURL      *string `json:"avatarUrl"`
	Points         *int    `json:"points"`
	Level          *string `json:"level"`
	CheckedInToday *bool   `json:"checkedInToday"`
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
	Slug                   string        `json:"slug"`
	Title                  string        `json:"title"`
	ShareSize              *string       `json:"shareSize"`
	Size                   string        `json:"size"`
	SizeText               string        `json:"sizeText"`
	PanType                string        `json:"panType"`
	PanLabel               string        `json:"panLabel"`
	PanTone                string        `json:"panTone"`
	PanHint                string        `json:"panHint"`
	SupportedByFbz         bool          `json:"supportedByFbz"`
	SupportedDeliveryModes []string      `json:"supportedDeliveryModes"`
	CanPreviewFiles        bool          `json:"canPreviewFiles"`
	Tags                   []ResourceTag `json:"tags"`
	Score                  int           `json:"score"`
	IsOfficial             bool          `json:"isOfficial"`
	UnlockPoints           int           `json:"unlockPoints"`
	EffectivePoints        int           `json:"effectivePoints"`
	IsUnlocked             bool          `json:"isUnlocked"`
	PointsLabel            string        `json:"pointsLabel"`
	PointsTone             string        `json:"pointsTone"`
	ValidateStatus         string        `json:"validateStatus"`
	StatusBadge            StatusBadge   `json:"statusBadge"`
	ValidateMessage        *string       `json:"validateMessage"`
	LastValidatedAt        *string       `json:"lastValidatedAt"`
	UnlockedUsersCount     int           `json:"unlockedUsersCount"`
	Remark                 *string       `json:"remark"`
	MediaURL               *string       `json:"mediaUrl"`
	CreatedAt              *string       `json:"createdAt"`
	UpdatedAt              *string       `json:"updatedAt"`
	Sharer                 SharerInfo    `json:"sharer"`
	Season                 int           `json:"season,omitempty"`
	Episodes               []int         `json:"episodes,omitempty"`
	Through                int           `json:"through,omitempty"`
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

	noNetwork := in.DryRun || in.ReadOnly || req.DryRun || req.ReadOnly
	action := strings.TrimSpace(req.Action)

	// Dispatch by action BEFORE any optional HostAPI config fetch so local,
	// read-only, dryRun, and unsupported actions never trigger network I/O.
	switch action {
	case "checkin":
		return okResponse(map[string]any{
			"message": "爱影渠道免签到，搜索免费（受月度次数限制）",
		}), nil
	case "auth_start", "auth_poll", "auth_revoke":
		return errResponse("unsupported_action", "爱影插件通过 Telegram StringSession 认证，请在左侧「Telegram 配置」页面填写、更新或清空凭据"), nil
	case "preview_files":
		return s.handlePreviewFiles(ctx, req.Payload, noNetwork), nil
	case "unlock":
		return s.handleUnlock(ctx, req.Payload), nil
	case "auth_status":
		cfg, cfgErr, fetchErr := s.loadConfig(ctx, in, noNetwork)
		if fetchErr != nil {
			return errResponse("configuration_error", "无法读取插件配置"), nil
		}
		return s.handleAuthStatus(cfg, cfgErr), nil
	case "me":
		cfg, cfgErr, fetchErr := s.loadConfig(ctx, in, noNetwork)
		if fetchErr != nil {
			return errResponse("configuration_error", "无法读取插件配置"), nil
		}
		return s.handleMe(cfg, cfgErr), nil
	case "search":
		return s.handleSearch(ctx, in, req, noNetwork), nil
	default:
		return errResponse("unsupported_action", "不支持的资源源动作"), nil
	}
}

func (s *Service) loadConfig(ctx context.Context, in fbz.Invocation, noNetwork bool) (config, error, error) {
	configValues := in.Config
	if !noNetwork && !hasRequiredInlineConfig(configValues) {
		host, err := in.ResolveHost()
		if err != nil {
			return config{}, nil, err
		}
		if host != nil {
			fetched, err := host.Config(ctx)
			if err != nil {
				return config{}, nil, err
			}
			merged := make(map[string]json.RawMessage, len(fetched)+len(configValues))
			for k, v := range fetched {
				merged[k] = v
			}
			for k, v := range configValues {
				merged[k] = v
			}
			configValues = merged
		}
	}
	cfg, cfgErr := readConfig(configValues)
	if cfgErr == nil {
		cfgErr = cfg.validate()
	}
	return cfg, cfgErr, nil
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
		ID:             "aiying-tg",
		Username:       "@" + bot,
		Nickname:       nickname,
		AvatarURL:      nil,
		Points:         snap.Remaining,
		Level:          nil,
		CheckedInToday: nil,
	}, snap
}

func (s *Service) handleAuthStatus(cfg config, cfgErr error) ActionResponse {
	if cfgErr != nil {
		return okResponse(map[string]any{
			"bridgeReady":     false,
			"connected":       false,
			"bound":           false,
			"status":          "unbound",
			"authMode":        "session_configured",
			"sessionVerified": false,
			"message":         cfgErr.Error(),
			"profile":         nil,
		})
	}
	profile, snap := s.buildProfile(cfg)
	data := map[string]any{
		"bridgeReady":     true,
		"connected":       true,
		"bound":           true,
		"status":          "active",
		"authMode":        "session_configured",
		"sessionVerified": false,
		"profile":         profile,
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
		"id":              profile.ID,
		"username":        profile.Username,
		"nickname":        profile.Nickname,
		"avatarUrl":       profile.AvatarURL,
		"points":          profile.Points,
		"level":           profile.Level,
		"checkedInToday":  profile.CheckedInToday,
		"authMode":        "session_configured",
		"sessionVerified": false,
		"queriesToday":    snap.Queries,
		"quotaDay":        snap.Day,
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
	Refresh   bool    `json:"refresh"`
	DryRun    bool    `json:"dryRun"`
	ReadOnly  bool    `json:"readOnly"`
}

func buildSearchCacheKey(mediaType string, tmdbID int, botUsername string, enableMagnet bool, maxPages int, limit int, season int, episodes []int, title string) string {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	bot := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(botUsername), "@"))
	if bot == "" {
		bot = "ayclub_bot"
	}
	effMaxPages := aiying.NormalizeMaxPages(maxPages)
	effLimit := aiying.NormalizeSearchLimit(limit, aiying.MaxSearchLimit)
	normTitle := strings.ToLower(strings.TrimSpace(aiying.NormalizeHorizontalSpace(title)))
	titleDigest := "-"
	if normTitle != "" {
		sum := sha256.Sum256([]byte(normTitle))
		titleDigest = hex.EncodeToString(sum[:])
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s|%d|bot=%s|m=%t|p=%d|lim=%d", mt, tmdbID, bot, enableMagnet, effMaxPages, effLimit)
	if season > 0 {
		fmt.Fprintf(&b, "|s=%d", season)
	}
	if len(episodes) > 0 {
		eps := append([]int(nil), episodes...)
		slices.Sort(eps)
		eps = slices.Compact(eps)
		b.WriteString("|e=")
		for i, ep := range eps {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(ep))
		}
	}
	fmt.Fprintf(&b, "|t=%s", titleDigest)
	return b.String()
}

func sanitizeSearchItems(items []SearchItem, tmdbID int) {
	for i := range items {
		cleanedTitle := aiying.SanitizeDisplayText(items[i].Title)
		if cleanedTitle == "" {
			cleanedTitle = fmt.Sprintf("爱影资源 #%d", tmdbID)
		}
		items[i].Title = cleanedTitle
		items[i].Size = aiying.SanitizeDisplayText(items[i].Size)
		items[i].SizeText = aiying.SanitizeDisplayText(items[i].SizeText)
		if items[i].ShareSize != nil {
			cleanedShareSize := aiying.SanitizeDisplayText(*items[i].ShareSize)
			if cleanedShareSize == "" {
				items[i].ShareSize = nil
			} else {
				items[i].ShareSize = &cleanedShareSize
			}
		}
		if items[i].Remark != nil {
			cleanedRemark := aiying.SanitizeDisplayText(*items[i].Remark)
			if cleanedRemark == "" {
				items[i].Remark = nil
			} else {
				items[i].Remark = &cleanedRemark
			}
		}
		if items[i].MediaURL != nil {
			cleanedMedia := aiying.SanitizeDisplayText(*items[i].MediaURL)
			if cleanedMedia == "" {
				items[i].MediaURL = nil
			} else {
				items[i].MediaURL = &cleanedMedia
			}
		}
	}
}

func normalizeSearchItemPreviewFlags(items []SearchItem) {
	for i := range items {
		if items[i].PanType == "115" {
			items[i].CanPreviewFiles = items[i].ValidateStatus != "invalid"
		}
	}
}

func (s *Service) lookupSearchCache(
	ctx context.Context,
	cacheKey string,
	mediaType string,
	tmdbID int,
	hitTTL time.Duration,
	emptyTTL time.Duration,
) (ActionResponse, bool) {
	if hitTTL <= 0 && emptyTTL <= 0 {
		return ActionResponse{}, false
	}
	now := s.now()
	entry, found, err := s.db.GetSearchCache(ctx, cacheKey, now)
	if err != nil || !found {
		return ActionResponse{}, false
	}
	var cachedItems []SearchItem
	if json.Unmarshal([]byte(entry.ItemsJSON), &cachedItems) != nil || cachedItems == nil {
		return ActionResponse{}, false
	}
	cacheAllowed := (len(cachedItems) > 0 && hitTTL > 0) || (len(cachedItems) == 0 && emptyTTL > 0)
	if !cacheAllowed {
		return ActionResponse{}, false
	}
	if len(cachedItems) > 0 {
		slugs := make([]string, 0, len(cachedItems))
		for _, item := range cachedItems {
			slugs = append(slugs, item.Slug)
		}
		ok, err := s.db.HasAllResources(ctx, slugs, now)
		if err != nil || !ok {
			return ActionResponse{}, false
		}
	}
	sanitizeSearchItems(cachedItems, tmdbID)
	normalizeSearchItemPreviewFlags(cachedItems)
	panCounts := map[string]int{}
	for _, item := range cachedItems {
		panCounts[item.PanType]++
	}
	return okResponse(map[string]any{
		"mediaType": mediaType,
		"tmdbId":    tmdbID,
		"total":     len(cachedItems),
		"items":     cachedItems,
		"panCounts": panCounts,
		"cached":    true,
	}), true
}

func (s *Service) handleSearch(ctx context.Context, in fbz.Invocation, req actionRequest, noNetwork bool) ActionResponse {
	var payload searchPayload
	if len(req.Payload) > 0 && json.Unmarshal(req.Payload, &payload) != nil {
		return errResponse("invalid_argument", "搜索参数格式无效")
	}
	mediaType := strings.ToLower(strings.TrimSpace(payload.MediaType))
	if (mediaType != "movie" && mediaType != "tv") || payload.TMDBID <= 0 {
		return errResponse("invalid_argument", "mediaType 必须为 movie 或 tv，且 tmdbId 必须为正整数")
	}

	if noNetwork || payload.DryRun || payload.ReadOnly {
		return okResponse(map[string]any{
			"dryRun":    true,
			"mediaType": mediaType,
			"tmdbId":    int(payload.TMDBID),
			"total":     0,
			"items":     []SearchItem{},
			"panCounts": map[string]int{},
		})
	}

	cfg, cfgErr, fetchErr := s.loadConfig(ctx, in, false)
	if fetchErr != nil {
		return errResponse("configuration_error", "无法读取插件配置")
	}
	if cfgErr != nil {
		return errResponse("unauthorized", cfgErr.Error())
	}

	limit := aiying.NormalizeSearchLimit(int(payload.Limit), aiying.MaxSearchLimit)
	maxPages := aiying.NormalizeMaxPages(int(cfg.MaxPages))
	tmdbID := int(payload.TMDBID)
	cacheKey := buildSearchCacheKey(mediaType, tmdbID, cfg.botName(), cfg.EnableMagnet, maxPages, limit, int(payload.Season), payload.Episodes, payload.Title)
	hitTTL := time.Duration(cfg.SearchCacheTTLHours) * time.Hour
	emptyTTL := time.Duration(cfg.EmptyCacheTTLHours) * time.Hour

	if !payload.Refresh {
		if cachedResp, ok := s.lookupSearchCache(ctx, cacheKey, mediaType, tmdbID, hitTTL, emptyTTL); ok {
			return cachedResp
		}
	}

	tgCfg, err := cfg.telegram(ctx)
	if err != nil {
		if s.logger != nil {
			s.logger.WarnContext(ctx, "Aiying search rejected before Telegram dispatch",
				"stage", "budget_check",
				"error_code", string(resources.Reason(err)),
				"reason", "insufficient_request_budget",
				"media_type", mediaType,
				"tmdb_id", tmdbID,
			)
		}
		return s.mapSearchError(resources.Reason(err))
	}

	q := resources.Query{
		Title:           strings.TrimSpace(payload.Title),
		MediaType:       mediaType,
		TMDBID:          tmdbID,
		Year:            int(payload.Year),
		Season:          int(payload.Season),
		SeasonSpecified: int(payload.Season) > 0,
		Episodes:        payload.Episodes,
		Limit:           limit,
	}

	if s.beforeFlight != nil {
		s.beforeFlight()
	}

	resp, completed := s.flights.Do(
		ctx,
		cacheKey,
		defaultSearchFlightBudget,
		func(workCtx context.Context) ActionResponse {
			// Double-check search_cache inside the singleflight leader so a caller
			// that missed the fast-path check right before an earlier leader saved
			// cache does not burn a duplicate Telegram query.
			if !payload.Refresh {
				if cachedResp, ok := s.lookupSearchCache(workCtx, cacheKey, mediaType, tmdbID, hitTTL, emptyTTL); ok {
					return cachedResp
				}
			}
			return s.executeLiveSearch(workCtx, cfg, tgCfg, q, cacheKey, mediaType, tmdbID, hitTTL, emptyTTL)
		},
		func() ActionResponse {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "Aiying search flight recovered from panic",
					"stage", "singleflight_leader",
					"error_code", "internal_error",
					"reason", "recovered_panic",
					"media_type", mediaType,
					"tmdb_id", tmdbID,
				)
			}
			return errResponse("internal_error", "爱影搜索内部异常，请稍后重试")
		},
	)
	if !completed {
		if s.logger != nil {
			s.logger.WarnContext(ctx, "Aiying search waiter canceled while coalesced flight in progress",
				"stage", "singleflight_wait",
				"error_code", string(resources.Timeout),
				"reason", "waiter_context_done",
				"media_type", mediaType,
				"tmdb_id", tmdbID,
			)
		}
		return s.mapSearchError(resources.Timeout)
	}
	return resp
}

func (s *Service) executeLiveSearch(
	ctx context.Context,
	cfg config,
	tgCfg aiying.Config,
	q resources.Query,
	cacheKey string,
	mediaType string,
	tmdbID int,
	hitTTL time.Duration,
	emptyTTL time.Duration,
) ActionResponse {
	res, err := s.search.Search(ctx, tgCfg, q)
	if err != nil {
		code := resources.Reason(err)
		if code == resources.NoMatch {
			if res.Complete {
				now := s.now()
				if emptyTTL > 0 {
					if saveErr := s.db.PutSearchCache(ctx, store.CachedSearch{
						CacheKey:  cacheKey,
						MediaType: mediaType,
						TMDBID:    strconv.Itoa(tmdbID),
						ItemsJSON: "[]",
						Total:     0,
						CreatedAt: now,
						ExpiresAt: now.Add(emptyTTL),
					}, now); saveErr != nil && s.logger != nil {
						s.logger.WarnContext(ctx, "Aiying empty search cache write failed", "error", saveErr.Error())
					}
				} else {
					if delErr := s.db.DeleteSearchCache(ctx, cacheKey); delErr != nil && s.logger != nil {
						s.logger.WarnContext(ctx, "Aiying stale search cache invalidation failed", "error", delErr.Error())
					}
				}
			}
			return okResponse(map[string]any{
				"mediaType": mediaType,
				"tmdbId":    tmdbID,
				"total":     0,
				"items":     []SearchItem{},
				"panCounts": map[string]int{},
			})
		}
		return s.mapSearchError(code)
	}
	candidates := res.Candidates

	now := s.now()
	nowRFC3339 := now.UTC().Format(time.RFC3339)
	expiresAt := now.Add(store.DefaultCacheTTL)
	var searchCacheExpiresAt time.Time
	if len(candidates) > 0 && hitTTL > 0 {
		searchCacheExpiresAt = now.Add(hitTTL)
		if aligned := searchCacheExpiresAt.Add(time.Hour); aligned.After(expiresAt) {
			expiresAt = aligned
		}
	}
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
		slug := makeSlug(mediaType, tmdbID, c)
		fullURL := buildFullURL(meta.PanType, c.URL, c.Password)
		title := aiying.SanitizeDisplayText(c.Title)
		cleanRawMultiline := aiying.SanitizeMultilineText(c.RawText)
		cleanRawText := aiying.SanitizeDisplayText(cleanRawMultiline)
		sizeText := strings.TrimSpace(aiying.SanitizeDisplayText(c.Size))
		if sizeText == "" {
			sizeText = extractSizeText(strings.TrimSpace(title + "\n" + cleanRawMultiline))
		}
		cForTags := c
		cForTags.Title = title
		cForTags.Size = sizeText
		cForTags.RawText = cleanRawMultiline
		tags := extractTags(cForTags, mediaType)
		score := scoreItem(meta.PanType, tags)
		if title == "" {
			title = fmt.Sprintf("爱影资源 #%d", tmdbID)
		}
		var shareSize *string
		if sizeText != "" {
			sz := sizeText
			shareSize = &sz
		}
		createdStr := nowRFC3339
		updatedStr := nowRFC3339

		item := SearchItem{
			Slug:                   slug,
			Title:                  title,
			ShareSize:              shareSize,
			Size:                   sizeText,
			SizeText:               sizeText,
			PanType:                meta.PanType,
			PanLabel:               meta.PanLabel,
			PanTone:                meta.PanTone,
			PanHint:                meta.PanHint,
			SupportedByFbz:         meta.SupportedByFbz,
			SupportedDeliveryModes: meta.SupportedDeliveryModes,
			CanPreviewFiles:        meta.CanPreviewFiles,
			Tags:                   tags,
			Score:                  score,
			IsOfficial:             false,
			UnlockPoints:           0,
			EffectivePoints:        0,
			IsUnlocked:             true,
			PointsLabel:            "免费 · 0 积分",
			PointsTone:             "success",
			ValidateStatus:         "pending",
			StatusBadge: StatusBadge{
				Label: "待检测",
				Tone:  "subtle",
			},
			ValidateMessage:    nil,
			LastValidatedAt:    nil,
			UnlockedUsersCount: 0,
			Remark:             nil,
			MediaURL:           nil,
			CreatedAt:          &createdStr,
			UpdatedAt:          &updatedStr,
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
			score: score,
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
			TMDBID:     tmdbID,
			RawText:    cleanRawText,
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
	sanitizeSearchItems(items, tmdbID)
	normalizeSearchItemPreviewFlags(items)

	if len(cached) > 0 {
		if err := s.db.PutResources(ctx, cached, now); err != nil {
			return errResponse("internal_error", "保存资源缓存失败")
		}
	}

	if res.Complete {
		if len(items) > 0 {
			if hitTTL > 0 {
				if encoded, err := json.Marshal(items); err == nil {
					if saveErr := s.db.PutSearchCache(ctx, store.CachedSearch{
						CacheKey:  cacheKey,
						MediaType: mediaType,
						TMDBID:    strconv.Itoa(tmdbID),
						ItemsJSON: string(encoded),
						Total:     len(items),
						CreatedAt: now,
						ExpiresAt: searchCacheExpiresAt,
					}, now); saveErr != nil && s.logger != nil {
						s.logger.WarnContext(ctx, "Aiying search cache write failed", "error", saveErr.Error())
					}
				}
			} else {
				if delErr := s.db.DeleteSearchCache(ctx, cacheKey); delErr != nil && s.logger != nil {
					s.logger.WarnContext(ctx, "Aiying stale search cache invalidation failed", "error", delErr.Error())
				}
			}
		} else {
			if emptyTTL > 0 {
				if saveErr := s.db.PutSearchCache(ctx, store.CachedSearch{
					CacheKey:  cacheKey,
					MediaType: mediaType,
					TMDBID:    strconv.Itoa(tmdbID),
					ItemsJSON: "[]",
					Total:     0,
					CreatedAt: now,
					ExpiresAt: now.Add(emptyTTL),
				}, now); saveErr != nil && s.logger != nil {
					s.logger.WarnContext(ctx, "Aiying empty search cache write failed", "error", saveErr.Error())
				}
			} else {
				if delErr := s.db.DeleteSearchCache(ctx, cacheKey); delErr != nil && s.logger != nil {
					s.logger.WarnContext(ctx, "Aiying stale search cache invalidation failed", "error", delErr.Error())
				}
			}
		}
	}

	return okResponse(map[string]any{
		"mediaType": mediaType,
		"tmdbId":    tmdbID,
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
	Slug            string          `json:"slug"`
	ResourceSlug    string          `json:"resourceSlug"`
	Season          *flexInt        `json:"season"`
	MissingEpisodes json.RawMessage `json:"missingEpisodes"`
	Refresh         bool            `json:"refresh"`
	DryRun          bool            `json:"dryRun"`
	ReadOnly        bool            `json:"readOnly"`
}

func (s *Service) handlePreviewFiles(ctx context.Context, raw json.RawMessage, noNetwork bool) ActionResponse {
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

	missingSet, err := parseMissingEpisodes(payload.MissingEpisodes, payload.Season)
	if err != nil {
		return errResponse("invalid_argument", err.Error())
	}

	now := s.now()
	res, found, err := s.db.GetResource(ctx, slug, now)
	if err != nil {
		return errResponse("internal_error", "读取资源缓存失败")
	}
	if !found {
		return errResponse("not_found", "资源缓存已过期，请重新搜索")
	}

	defaultSeason := 1
	if payload.Season != nil {
		defaultSeason = int(*payload.Season)
	}

	if res.PanType == "ed2k" {
		return okResponse(previewED2K(aiying.CleanDisplayTitle(res.Title), res.URL, missingSet, defaultSeason))
	}
	if res.PanType != "115" {
		return errResponse("preview_unsupported", "当前资源类型不支持文件预览")
	}

	effectiveNoNetwork := noNetwork || payload.DryRun || payload.ReadOnly
	fallbackTitle := aiying.CleanDisplayTitle(res.Title)

	if !payload.Refresh && !effectiveNoNetwork {
		if cached, ok, err := s.db.GetPreviewCache(ctx, slug, now); err == nil && ok {
			var cachedFiles []share115.File
			if json.Unmarshal([]byte(cached.FilesJSON), &cachedFiles) == nil {
				title := cached.ShareTitle
				if strings.TrimSpace(title) == "" {
					title = fallbackTitle
				}
				status := cached.ValidateStatus
				label := cached.ShareStateLabel
				msg := cached.ValidateMessage
				if !share115.IsValidShareState(cached.ShareState) {
					status = "invalid"
					if strings.TrimSpace(label) == "" {
						label = share115.ShareStateLabel(cached.ShareState)
					}
					if strings.TrimSpace(msg) == "" {
						msg = share115.InvalidShareStateMessage(cached.ShareState)
					}
					cachedFiles = nil
				}
				return okResponse(preview115(
					title,
					cached.ShareState,
					label,
					status,
					msg,
					cachedFiles,
					missingSet,
					defaultSeason,
				))
			}
		}
	}

	if effectiveNoNetwork {
		return okResponse(map[string]any{
			"dryRun":                 true,
			"provider":               "115",
			"shareTitle":             fallbackTitle,
			"shareState":             nil,
			"shareStateLabel":        "",
			"resultType":             "files",
			"validateStatus":         nil,
			"validateMessage":        nil,
			"fileCount":              0,
			"videoCount":             0,
			"totalBytes":             0,
			"allDetectedEpisodes":    []string{},
			"matchedMissingEpisodes": []string{},
			"matchedMissingCount":    0,
			"files":                  []PreviewFile{},
		})
	}

	shareCode, receiveCode, extractErr := share115.ExtractShareInfo(res.URL, res.FullURL, res.AccessCode)
	if extractErr != nil {
		label := "链接无效"
		msg := "115 分享链接格式无效"
		if errors.Is(extractErr, share115.ErrInvalidPasscode) {
			label = "提取码错误"
			msg = "115 分享提取码格式无效"
		}
		s.savePreviewCacheIfClean(ctx, store.CachedPreview{
			Slug:            slug,
			Provider:        "115",
			ShareTitle:      fallbackTitle,
			ShareState:      0,
			ShareStateLabel: label,
			ValidateStatus:  "invalid",
			ValidateMessage: msg,
			FilesJSON:       "[]",
			CreatedAt:       now,
			ExpiresAt:       now.Add(previewInvalidCacheTTL),
		}, "", nil, shareCode, receiveCode, now)
		return okResponse(preview115(fallbackTitle, 0, label, "invalid", msg, nil, missingSet, defaultSeason))
	}

	client := s.share115
	if client == nil {
		client = share115.NewClient()
	}
	started := s.now()
	snap, snapErr := client.Snapshot(ctx, shareCode, receiveCode)
	if snapErr != nil {
		elapsedMs := s.now().Sub(started).Milliseconds()
		if errors.Is(snapErr, share115.ErrShareInvalid) || errors.Is(snapErr, share115.ErrInvalidPasscode) {
			label := "已失效"
			msg := "115 分享链接已失效或不存在"
			if errors.Is(snapErr, share115.ErrInvalidPasscode) {
				label = "提取码错误"
				msg = "115 分享提取码错误"
			}
			nowAfter := s.now()
			s.savePreviewCacheIfClean(ctx, store.CachedPreview{
				Slug:            slug,
				Provider:        "115",
				ShareTitle:      fallbackTitle,
				ShareState:      0,
				ShareStateLabel: label,
				ValidateStatus:  "invalid",
				ValidateMessage: msg,
				FilesJSON:       "[]",
				CreatedAt:       nowAfter,
				ExpiresAt:       nowAfter.Add(previewInvalidCacheTTL),
			}, "", nil, shareCode, receiveCode, nowAfter)
			return okResponse(preview115(fallbackTitle, 0, label, "invalid", msg, nil, missingSet, defaultSeason))
		}
		if errors.Is(snapErr, share115.ErrRateLimited) {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "Aiying 115 share preview rate limited",
					"stage", "preview_115",
					"error_code", "rate_limited",
					"reason", "share_snap_rate_limited",
					"elapsed_ms", elapsedMs,
				)
			}
			return errResponse("rate_limited", "115 分享预览触发频控或暂时繁忙，请稍后重试")
		}
		if s.logger != nil {
			s.logger.WarnContext(ctx, "Aiying 115 share preview upstream failed",
				"stage", "preview_115",
				"error_code", "upstream_error",
				"reason", "share_snap_upstream_error",
				"elapsed_ms", elapsedMs,
			)
		}
		return errResponse("upstream_error", "获取 115 分享文件清单失败，请稍后重试")
	}

	shareTitle := aiying.SanitizeDisplayText(snap.ShareTitle)
	if shareTitle == "" {
		shareTitle = fallbackTitle
	}
	shareState := snap.ShareState
	shareStateLabel := share115.ShareStateLabel(shareState)
	nowAfter := s.now()

	if !share115.IsValidShareState(shareState) {
		msg := share115.InvalidShareStateMessage(shareState)
		s.savePreviewCacheIfClean(ctx, store.CachedPreview{
			Slug:            slug,
			Provider:        "115",
			ShareTitle:      shareTitle,
			ShareState:      shareState,
			ShareStateLabel: shareStateLabel,
			ValidateStatus:  "invalid",
			ValidateMessage: msg,
			FilesJSON:       "[]",
			CreatedAt:       nowAfter,
			ExpiresAt:       nowAfter.Add(previewInvalidCacheTTL),
		}, snap.ShareTitle, nil, shareCode, receiveCode, nowAfter)
		return okResponse(preview115(
			shareTitle,
			shareState,
			shareStateLabel,
			"invalid",
			msg,
			nil,
			missingSet,
			defaultSeason,
		))
	}

	if encodedFiles, err := json.Marshal(snap.Files); err == nil {
		s.savePreviewCacheIfClean(ctx, store.CachedPreview{
			Slug:            slug,
			Provider:        "115",
			ShareTitle:      shareTitle,
			ShareState:      shareState,
			ShareStateLabel: shareStateLabel,
			ValidateStatus:  "valid",
			ValidateMessage: "",
			FilesJSON:       string(encodedFiles),
			CreatedAt:       nowAfter,
			ExpiresAt:       nowAfter.Add(previewValidCacheTTL),
		}, snap.ShareTitle, snap.Files, shareCode, receiveCode, nowAfter)
	}

	return okResponse(preview115(
		shareTitle,
		shareState,
		shareStateLabel,
		"valid",
		"",
		snap.Files,
		missingSet,
		defaultSeason,
	))
}

var previewSensitiveMarkers = []string{
	"115.com/s/",
	"115cdn.com/s/",
	"anxia.com/s/",
	"password=",
	"pwd=",
	"receive_code=",
}

func previewFieldContainsSensitive(field, lowerShareCode, lowerReceiveCode string) bool {
	if field == "" {
		return false
	}
	lower := strings.ToLower(field)
	if lowerShareCode != "" && strings.Contains(lower, lowerShareCode) {
		return true
	}
	if lowerReceiveCode != "" {
		if len(lowerReceiveCode) >= 3 {
			if strings.Contains(lower, lowerReceiveCode) {
				return true
			}
		} else if containsBoundedToken(lower, lowerReceiveCode) {
			return true
		}
	}
	for _, marker := range previewSensitiveMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func containsBoundedToken(s, token string) bool {
	if token == "" || len(token) > len(s) {
		return false
	}
	offset := 0
	for offset <= len(s)-len(token) {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || !isASCIIAlphaNum(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func previewContainsSensitiveMaterial(entry store.CachedPreview, rawShareTitle string, files []share115.File, shareCode, receiveCode string) bool {
	lowerShareCode := strings.ToLower(strings.TrimSpace(shareCode))
	lowerReceiveCode := strings.ToLower(strings.TrimSpace(receiveCode))
	for _, field := range []string{entry.ShareTitle, rawShareTitle, entry.ValidateMessage, entry.ShareStateLabel} {
		if previewFieldContainsSensitive(field, lowerShareCode, lowerReceiveCode) {
			return true
		}
	}
	for _, f := range files {
		for _, field := range []string{f.FileID, f.Name, f.Path, f.Extension, f.SHA1} {
			if previewFieldContainsSensitive(field, lowerShareCode, lowerReceiveCode) {
				return true
			}
		}
	}
	return false
}

func (s *Service) savePreviewCacheIfClean(
	ctx context.Context,
	entry store.CachedPreview,
	rawShareTitle string,
	files []share115.File,
	shareCode string,
	receiveCode string,
	now time.Time,
) {
	if previewContainsSensitiveMaterial(entry, rawShareTitle, files, shareCode, receiveCode) {
		return
	}
	if err := s.db.PutPreviewCache(ctx, entry, now); err != nil && s.logger != nil {
		s.logger.WarnContext(ctx, "Aiying preview cache write failed", "error", err.Error())
	}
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
