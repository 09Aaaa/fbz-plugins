package service

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/cloud115"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

type searcher interface {
	Search(context.Context, aiying.Config, resources.Query) ([]aiying.Candidate, error)
	Status() (aiying.Snapshot, bool)
}

type transferer interface {
	Prepare(context.Context, cloud115.Plan) (cloud115.Plan, error)
	Submit(context.Context, cloud115.Plan) (bool, error)
}

type Service struct {
	db          *store.Store
	search      searcher
	engine      *aiying.Engine
	connections *aiying.GogramConnections
	slot        chan struct{}
	now         func() time.Time
	cloud       func(config) (transferer, error)
	closeCloud  func()
	logger      *logx.Logger
}

func New(ctx context.Context, db *store.Store, logger *logx.Logger) (*Service, error) {
	state, last, err := db.LoadQuota(ctx)
	if err != nil {
		return nil, err
	}
	if err = db.RecoverDispatches(ctx, time.Now()); err != nil {
		return nil, err
	}
	connections := &aiying.GogramConnections{}
	engine := aiying.NewEngine(connections.Open)
	engine.RestoreQuota(state, last)
	engine.SetQuotaRecorder(db.SaveQuota)
	engine.SetLogger(logger)
	throttle := cloud115.NewBatchThrottle(cloud115.ThrottleConfig{})
	var cloudMu sync.Mutex
	var activeClient *cloud115.HTTPClient
	var manager *cloud115.TransferService
	var lastCookie, lastProxy string
	s := &Service{db: db, search: engine, engine: engine, connections: connections, slot: make(chan struct{}, 1), now: time.Now, logger: logger}
	s.cloud = func(c config) (transferer, error) {
		cloudMu.Lock()
		defer cloudMu.Unlock()
		if manager == nil || lastCookie != c.Cookie || lastProxy != c.CloudProxy {
			client, err := cloud115.NewClientWithOptions(cloud115.Options{
				Cookie: c.Cookie, ProxyURL: c.CloudProxy, Throttle: throttle, Logger: logger,
			})
			if err != nil {
				return nil, err
			}
			if activeClient != nil {
				activeClient.CloseIdleConnections()
			}
			activeClient = client
			manager = cloud115.NewTransferService(client)
			lastCookie, lastProxy = c.Cookie, c.CloudProxy
		}
		return manager, nil
	}
	s.closeCloud = func() {
		cloudMu.Lock()
		defer cloudMu.Unlock()
		if activeClient != nil {
			activeClient.CloseIdleConnections()
			activeClient = nil
			manager = nil
		}
	}
	return s, nil
}

func (s *Service) Close() {
	if s.closeCloud != nil {
		s.closeCloud()
	}
	if s.engine != nil {
		s.engine.Close()
	}
	if s.connections != nil {
		s.connections.Reset()
	}
}

func (s *Service) take(ctx context.Context) (func(), bool) {
	select {
	case s.slot <- struct{}{}:
		release := func() { <-s.slot }
		if ctx.Err() != nil {
			release()
			return nil, false
		}
		return release, true
	case <-ctx.Done():
		return nil, false
	}
}

type Reply struct {
	Outcome   string `json:"outcome"`
	Message   string `json:"message,omitempty"`
	RequestID string `json:"requestId,omitempty"`
	DryRun    bool   `json:"dryRun,omitempty"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
}

func (s *Service) Handle(ctx context.Context, in fbz.Invocation) (any, error) {
	isRequest := in.Handler == "requests.dispatch"
	if !isRequest && (in.DryRun || in.ReadOnly) {
		return map[string]any{"ok": true, "dryRun": in.DryRun, "readOnly": in.ReadOnly}, nil
	}
	configValues := in.Config
	if len(configValues) == 0 && in.Host != nil {
		values, err := in.Host.Config(ctx)
		if err != nil {
			return nil, err
		}
		configValues = values
	}
	cfg, err := readConfig(configValues)
	if err != nil {
		if isRequest {
			return Reply{Outcome: "configuration", Message: "爱影参数类型无效"}, nil
		}
		return map[string]any{"ok": true, "outcome": "configuration"}, nil
	}
	if isRequest {
		return s.dispatch(ctx, in, cfg)
	}
	switch in.Handler {
	case "missing.onDetected":
		if !cfg.MissingHook {
			return nil, nil
		}
		return s.onMissing(ctx, in, cfg)
	case "scheduler.onTick":
		if !cfg.Sweep {
			return nil, nil
		}
		return s.onTick(ctx, in, cfg)
	default:
		return nil, errors.New("unknown handler")
	}
}

func (s *Service) log(level slog.Level, message string) {
	if s.logger != nil {
		s.logger.Log(context.Background(), level, message)
	}
}

func (s *Service) alertLimit(ctx context.Context, h *fbz.HostAPI, c config, err error) {
	if h == nil || strings.TrimSpace(c.NotifyChannel) == "" {
		return
	}
	reason := resources.Reason(err)
	if !reason.IsThrottle() {
		return
	}
	snapshot, _ := s.search.Status()
	now := s.now()
	if snapshot.BackoffUntil == nil || !snapshot.BackoffUntil.After(now) {
		return
	}
	once, err := s.db.ClaimNotice(ctx, string(reason), *snapshot.BackoffUntil, now)
	if err != nil || !once {
		return
	}
	if err := h.Notify(ctx, c.NotifyChannel, "爱影搜索暂停",
		"原因 "+string(reason)+"，下次可尝试时间 "+snapshot.BackoffUntil.Format(time.RFC3339)); err != nil {
		s.log(slog.LevelWarn, "FBZ 爱影限流通知发送失败")
	}
}

func (s *Service) notify(ctx context.Context, h *fbz.HostAPI, c config, title, message string) {
	if h != nil && c.NotifySuccess && strings.TrimSpace(c.NotifyChannel) != "" {
		if err := h.Notify(ctx, c.NotifyChannel, title, message); err != nil {
			s.log(slog.LevelWarn, "FBZ 爱影成功通知发送失败")
		}
	}
}

func (s *Service) publish(ctx context.Context, h *fbz.HostAPI) (map[string]any, error) {
	counts, err := s.db.Summary(ctx)
	if err != nil {
		return nil, err
	}
	quota, active := s.search.Status()
	summary := map[string]any{"tasks": counts, "quota": quota, "searching": active}
	if h != nil {
		if err := h.PutKV(ctx, "aiying.summary", summary); err != nil {
			s.log(slog.LevelWarn, "FBZ 爱影状态摘要同步失败")
		}
	}
	return summary, nil
}
