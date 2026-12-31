package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

type request struct {
	ID             fbz.ID           `json:"requestId"`
	TMDBID         fbz.ID           `json:"tmdbId"`
	Title          string           `json:"title"`
	Year           int              `json:"year"`
	MediaType      string           `json:"mediaType"`
	SeasonNumbers  []int            `json:"seasonNumbers"`
	EpisodeTargets map[string][]int `json:"episodeTargets"`
	Automatic      bool             `json:"automatic"`
	Trigger        string           `json:"trigger"`
}

func (r request) scope() (store.Scope, error) {
	tmdb, err := strconv.ParseInt(string(r.TMDBID), 10, 32)
	scope := store.Scope{TMDBID: int(tmdb), MediaType: r.MediaType}
	if err != nil || tmdb <= 0 || r.ID == "" || len(r.ID) > 256 || strings.ContainsAny(string(r.ID), "\r\n\x00") ||
		(r.MediaType != "movie" && r.MediaType != "tv") || len(r.SeasonNumbers) > 100 || len(r.EpisodeTargets) > 100 {
		return scope, errors.New("求片 ID、TMDB ID 或媒体类型无效")
	}
	scope.Seasons = make(map[int][]int)
	for _, season := range r.SeasonNumbers {
		if season < 0 || season > 9999 || (r.MediaType == "movie" && season != 0) {
			return scope, errors.New("求片季号无效")
		}
		if r.MediaType == "tv" {
			scope.Seasons[season] = nil
		}
	}
	for key, eps := range r.EpisodeTargets {
		season, err := strconv.Atoi(key)
		if err != nil || strconv.Itoa(season) != key || season < 0 || season > 9999 || len(eps) > 500 || r.MediaType != "tv" {
			return scope, errors.New("求片选集作用域无效")
		}
		for _, ep := range eps {
			if ep < 1 || ep > 9999 {
				return scope, errors.New("求片集号无效")
			}
		}
		episodes := slices.Clone(eps)
		slices.Sort(episodes)
		scope.Seasons[season] = slices.Compact(episodes)
	}
	if len(scope.Seasons) > 100 {
		return scope, errors.New("求片最多包含 100 季")
	}
	return scope, nil
}

func (s *Service) dispatch(ctx context.Context, in fbz.Invocation, cfg config) (Reply, error) {
	if err := cfg.validate(); err != nil {
		return Reply{Outcome: "configuration", Message: err.Error()}, nil
	}
	var req request
	if json.Unmarshal(in.Payload, &req) != nil {
		return Reply{Outcome: "scope", Message: "求片载荷无效"}, nil
	}
	req.Title = strings.TrimSpace(req.Title)
	scope, err := req.scope()
	if err != nil {
		return Reply{Outcome: "scope", Message: err.Error()}, nil
	}
	if in.DryRun || in.ReadOnly {
		return Reply{Outcome: "accepted", RequestID: string(req.ID), Message: "参数与求片作用域校验通过",
			DryRun: in.DryRun, ReadOnly: in.ReadOnly}, nil
	}
	if (req.Automatic || req.Trigger == "automatic" || req.Trigger == "auto") && !cfg.AutoDispatch {
		return Reply{Outcome: "rejected", RequestID: string(req.ID), Message: "求片自动派发已关闭"}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(min(cfg.SearchTimeout, 22))*time.Second)
	defer cancel()
	reply := Reply{Outcome: "rejected", RequestID: string(req.ID)}
	unlock, ok := s.take(ctx)
	if !ok {
		reply.Message = "爱影正在处理其他任务，请稍后派发"
		return reply, nil
	}
	defer unlock()

	state, blocked, err := s.db.BeginDispatch(ctx, string(req.ID), in.IdempotencyKey, scope, s.now())
	if err != nil {
		return reply, err
	}
	switch state.Status {
	case "accepted", "partial":
		if json.Unmarshal(state.Response, &reply) != nil {
			return reply, errors.New("invalid stored FBZ dispatch receipt")
		}
		return reply, nil
	case "processing", "unconfirmed":
		reply.Outcome, reply.Message = "unconfirmed", "已有待核验的派发，请核对 115 与媒体库"
		return reply, nil
	}
	if blocked {
		reply.Outcome, reply.Message = "unconfirmed", "重叠工单或缺集正在处理或等待入库"
		return reply, nil
	}

	accepted, runErr, internalErr := s.runRequest(ctx, in.Host, cfg, req, scope)
	reply.Outcome, reply.Message = accepted.outcome(runErr)
	if internalErr != nil {
		if accepted.sent || accepted.uncertain {
			reply.Outcome, reply.Message = "unconfirmed", "提交状态需人工核验"
		} else {
			reply.Outcome, reply.Message = "rejected", "爱影暂时无法完成派发，请稍后重试"
		}
	}
	activeUntil := time.Time{}
	if accepted.sent {
		activeUntil = cfg.waitingUntil(s.now())
	}
	saveCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	if err := s.db.FinishDispatch(saveCtx, string(req.ID), reply.Outcome, reply, activeUntil, s.now()); err != nil {
		// The original processing reservation is deliberately retained on failed finalization.
		return Reply{Outcome: "unconfirmed", RequestID: string(req.ID), Message: "回执持久化未确认，请先核对 115"}, nil
	}
	if ctx.Err() == nil {
		s.alertLimit(ctx, in.Host, cfg, runErr)
		if accepted.sent {
			s.notify(ctx, in.Host, cfg, "爱影求片已提交", "已提交工单 "+string(req.ID)+" 的资源至 115")
		}
	}
	return reply, nil
}

type dispatchProgress struct {
	complete, sent, uncertain bool
	covered                   []int
}

func (p dispatchProgress) outcome(err error) (string, string) {
	switch {
	case p.uncertain:
		return "unconfirmed", "115 提交回执未确认，请人工核验"
	case p.complete:
		if p.sent {
			return "accepted", "已提交至 115，等待媒体库入库"
		}
		return "accepted", "所请求的内容已在媒体库"
	case p.sent:
		return "partial", "已提交部分资源，剩余范围仍缺失"
	case resources.Reason(err) == resources.Unauthorized:
		return "unauthorized", "Telegram 会话不可用，请重新配置"
	case resources.Reason(err).IsThrottle():
		return "rejected", "爱影当前处于搜索冷却，请稍后重试"
	default:
		return "rejected", "没有可安全提交的匹配资源"
	}
}

func (s *Service) runRequest(ctx context.Context, host *fbz.HostAPI, cfg config, req request, scope store.Scope) (dispatchProgress, error, error) {
	var progress dispatchProgress
	reader := inventoryReader{host: host, logger: s.logger}
	inv, err := reader.scan(ctx, scope.TMDBID, scope.MediaType, "", "")
	if err != nil {
		return progress, nil, err
	}
	if (scope.MediaType == "movie" && inv.movie) || (scope.MediaType == "tv" && len(scope.Seasons) == 0 && inv.any) {
		progress.complete = true
		return progress, nil, nil
	}
	seasons := slices.Sorted(maps.Keys(scope.Seasons))
	if len(seasons) == 0 {
		seasons = []int{0}
	}
	covered := 0
	var lastErr error
	for _, season := range seasons {
		eps := scope.Seasons[season]
		remaining := slices.DeleteFunc(slices.Clone(eps), func(ep int) bool { return inv.present[season][ep] })
		if scope.MediaType == "tv" && ((len(eps) > 0 && len(remaining) == 0) || (len(eps) == 0 && len(inv.present[season]) > 0)) {
			covered++
			continue
		}
		if ctx.Err() != nil {
			break
		}
		q := resources.Query{Title: req.Title, TMDBID: scope.TMDBID, Year: req.Year, MediaType: scope.MediaType,
			Season: season, Episodes: remaining, SeasonSpecified: len(scope.Seasons) > 0}
		moved, err, internal := s.fill(ctx, cfg, q, nil, len(eps) > 0)
		progress.sent = progress.sent || moved.sent
		progress.uncertain = progress.uncertain || moved.uncertain
		if internal != nil {
			return progress, err, internal
		}
		if moved.complete {
			covered++
		}
		if err != nil {
			lastErr = err
		}
		if progress.uncertain || resources.Reason(lastErr).IsThrottle() || resources.Reason(lastErr) == resources.Unauthorized {
			break
		}
	}
	progress.complete = covered == len(seasons)
	return progress, lastErr, nil
}
