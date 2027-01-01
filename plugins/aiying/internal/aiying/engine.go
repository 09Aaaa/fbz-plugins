package aiying

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
)

const (
	DefaultSearchLimit = 20
	MaxSearchLimit     = 50
	DefaultMaxPages    = 3
	MaxAllowedPages    = 20
)

type SearchResult struct {
	Candidates []Candidate
	Complete   bool
}

func NormalizeSearchLimit(limit, defaultLimit int) int {
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit <= 0 || limit > MaxSearchLimit {
		return MaxSearchLimit
	}
	return limit
}

func NormalizeMaxPages(maxPages int) int {
	if maxPages <= 0 {
		return DefaultMaxPages
	}
	return min(maxPages, MaxAllowedPages)
}

type Config struct {
	Enabled                      bool
	AppID                        int32
	AppHash, Session, Proxy, Bot string
	Timeout, MinInterval         time.Duration
	MaxPages                     int
	AllowPack, EnableMagnet      bool
}

type Conversation interface {
	Send(context.Context, string) (int32, error)
	Next(context.Context, int32, *Message) (Message, error)
	Click(context.Context, Message, Button) error
	Close()
}

type OpenConversation func(context.Context, Config) (Conversation, error)
type FloodWait time.Duration

func (FloodWait) Error() string { return "telegram flood wait" }

type Snapshot struct {
	Day           string         `json:"day"`
	Queries       int            `json:"queries_today"`
	Remaining     *int           `json:"bot_remaining,omitempty"`
	BackoffUntil  *time.Time     `json:"backoff_until,omitempty"`
	BackoffReason resources.Code `json:"backoff_reason,omitempty"`
}

type Engine struct {
	record         func(context.Context, Snapshot, time.Time) error
	logger         *logx.Logger
	slot           chan struct{}
	open           OpenConversation
	now            func() time.Time
	mu             sync.Mutex
	state          Snapshot
	last           time.Time
	pendingPersist bool
	cancel         context.CancelFunc
	active         bool
	closed         bool
}

func NewEngine(open OpenConversation) *Engine {
	return &Engine{slot: make(chan struct{}, 1), open: open, now: time.Now}
}

// SetQuotaRecorder wires durable quota accounting before the engine is published.
func (e *Engine) SetQuotaRecorder(record func(context.Context, Snapshot, time.Time) error) {
	e.record = record
}

// SetLogger wires quota diagnostics before the engine is published.
func (e *Engine) SetLogger(logger *logx.Logger) { e.logger = logger }

func (e *Engine) RestoreQuota(state Snapshot, last time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if state.BackoffReason == resources.QuotaExhausted && state.BackoffUntil != nil {
		// Legacy quota locks used Shanghai midnight without identifying the quota period.
		until := state.BackoffUntil.In(china)
		midnight := time.Date(until.Year(), until.Month(), until.Day(), 0, 0, 0, 0, china)
		if until.Equal(midnight) {
			state.BackoffUntil, state.BackoffReason = nil, ""
		}
	}
	e.state, e.last = state, last
}

func (e *Engine) persistQuota(ctx context.Context) error {
	if e.record == nil {
		return nil
	}
	e.mu.Lock()
	state, last := e.snapshotLocked(), e.last
	e.mu.Unlock()
	err := e.record(ctx, state, last)
	e.mu.Lock()
	if err != nil {
		e.pendingPersist = true
	} else {
		e.pendingPersist = false
	}
	e.mu.Unlock()
	if err != nil && e.logger != nil {
		e.logger.WarnContext(ctx, "Aiying quota persistence failed; retaining in-memory lock and will retry",
			"backoff_reason", state.BackoffReason,
			"has_backoff", state.BackoffUntil != nil,
		)
	}
	return err
}

const quotaProbeInterval = 20 * time.Minute

var china = time.FixedZone("Asia/Shanghai", 8*3600)
var (
	remainingNotice     = regexp.MustCompile(`(?:本月|今日|今天|当日)剩余(?:搜索)?(?:次数|额度|配额)\s*[：:]\s*([0-9]+)`)
	monthlyQuotaPeriod  = regexp.MustCompile(`本月|当月|每月|每个月|月度|自然月|月限|月额度|月次数|月配额|下月|次月`)
	shortQuotaPeriod    = regexp.MustCompile(`(?i)今日|今天|每日|每天|当日|当天|明日|明天|次日|日限额|日上限|24\s*(?:小?时|h\b)|小时|分钟|秒|稍后再试|请稍后|稍候|片刻|一会儿|频繁|临时|flood\s*_?\s*wait`)
	impliedMonthlyQuota = regexp.MustCompile(`(?:请求|查询)次数已?(?:用尽|用完|耗尽)`)
	quotaExhaustion     = regexp.MustCompile(`(?:额度|限额|配额|次数|上限|月限|限制)[^\r\n，。；,;!?！？]{0,12}(?:用尽|用完|耗尽|不足|已满|受限|已达|达到|超过|超出)|(?:已达|达到|超过|超出|触及|已满|用尽|用完|耗尽)[^\r\n，。；,;!?！？]{0,12}(?:额度|限额|配额|次数|上限|月限|限制)`)
	quotaNotExhausted   = regexp.MustCompile(`未(?:达到?|用尽|用完|耗尽|超过|超出)|没有(?:达到?|用尽|用完|耗尽|超过|超出)|尚未(?:受限|耗尽)`)
	rateNotice          = regexp.MustCompile(`^(?:❌|🚫|⛔|⚠️?)?\s*(?:操作|请求|搜索)?(?:太频繁|过于频繁|频率过高|限流|请勿频繁|请稍后再试)[^\r\n]{0,80}$`)
	rateSeconds         = regexp.MustCompile(`([0-9]+)\s*秒`)
	noResults           = regexp.MustCompile(`没有找到(?:相关)?资源|未找到(?:相关)?资源|暂无(?:相关)?资源|没有找到匹配`)
	pageNumber          = regexp.MustCompile(`第\s*([0-9]+)\s*页`)
	pageData            = regexp.MustCompile(`^page:([0-9a-fA-F]{16}):([0-9]+)$`)
)

func quotaNoticeReason(text string) resources.Code {
	if hasResourceLink(text) {
		return ""
	}
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("\r\n，。；,;!?！？", r) }) {
		if !quotaExhaustion.MatchString(clause) || quotaNotExhausted.MatchString(clause) {
			continue
		}
		if shortQuotaPeriod.MatchString(clause) {
			return resources.QuotaExhausted
		}
		if monthlyQuotaPeriod.MatchString(clause) || (monthlyQuotaPeriod.MatchString(text) && !shortQuotaPeriod.MatchString(text)) {
			return resources.MonthlyQuotaExhausted
		}
		if impliedMonthlyQuota.MatchString(clause) && !shortQuotaPeriod.MatchString(text) {
			return resources.MonthlyQuotaExhausted
		}
		return resources.QuotaExhausted
	}
	return ""
}

func (e *Engine) snapshotLocked() Snapshot {
	now := e.now().In(china)
	if day := now.Format("2006-01-02"); e.state.Day != day {
		e.state.Day, e.state.Queries, e.state.Remaining = day, 0, nil
	}
	if e.state.BackoffUntil != nil && !now.Before(*e.state.BackoffUntil) {
		e.state.BackoffUntil, e.state.BackoffReason = nil, ""
	}
	return e.state
}

func (e *Engine) Status() (Snapshot, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked(), e.active
}

func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	if e.cancel != nil {
		e.cancel()
	}
	e.mu.Unlock()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case e.slot <- struct{}{}:
		<-e.slot
	case <-timer.C:
	}
}

func (e *Engine) Cancel() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cancel != nil {
		e.cancel()
	}
}

func (e *Engine) block(until time.Time, reason resources.Code) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.BackoffUntil == nil || until.After(*e.state.BackoffUntil) {
		e.state.BackoffUntil, e.state.BackoffReason = &until, reason
	}
}

func (e *Engine) Search(parentCtx context.Context, cfg Config, q resources.Query) (SearchResult, error) {
	if !cfg.Enabled {
		return SearchResult{}, resources.Disabled
	}
	if cfg.Session == "" || cfg.AppID <= 0 || cfg.AppHash == "" {
		return SearchResult{}, resources.Unauthorized
	}
	title := strings.TrimSpace(q.Title)
	if q.TMDBID > 0 {
		title = strconv.Itoa(q.TMDBID)
	}
	if title == "" || len([]rune(title)) > 150 || strings.ContainsAny(title, "\r\n\x00") || unsafeSearch.MatchString(title) {
		return SearchResult{}, resources.NoMatch
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 45 * time.Second
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = 5 * time.Second
	}
	cfg.MaxPages = NormalizeMaxPages(cfg.MaxPages)
	ctx, cancel := context.WithTimeout(parentCtx, cfg.Timeout)
	defer cancel()
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	case <-ctx.Done():
		return SearchResult{}, ctx.Err()
	}
	if ctx.Err() != nil {
		return SearchResult{}, ctx.Err()
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return SearchResult{}, resources.Disabled
	}
	state := e.snapshotLocked()
	retryPersist := e.pendingPersist
	if state.BackoffUntil != nil {
		e.mu.Unlock()
		if retryPersist {
			retryCtx, retryCancel := context.WithTimeout(parentCtx, 1500*time.Millisecond)
			_ = e.persistQuota(retryCtx)
			retryCancel()
		}
		return SearchResult{}, state.BackoffReason
	}
	wait := e.last.Add(cfg.MinInterval).Sub(e.now())
	e.cancel = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.active, e.cancel = false, nil
		e.mu.Unlock()
	}()
	if retryPersist {
		if err := e.persistQuota(ctx); err != nil {
			return SearchResult{}, resources.Failed
		}
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return SearchResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	res, err := e.exchange(ctx, cfg, q, title)
	var flood FloodWait
	if errors.As(err, &flood) {
		e.block(e.now().Add(time.Duration(flood)), resources.RateLimited)
		err = resources.RateLimited
		res.Complete = false
	}
	acctTimeout := 2 * time.Second
	if parentDeadline, ok := parentCtx.Deadline(); ok {
		if rem := time.Until(parentDeadline); rem > 0 {
			acctTimeout = min(acctTimeout, rem)
		} else {
			acctTimeout = 500 * time.Millisecond
		}
	}
	accountingCtx, done := context.WithTimeout(context.WithoutCancel(parentCtx), acctTimeout)
	defer done()
	if saveErr := e.persistQuota(accountingCtx); saveErr != nil && err == nil && len(res.Candidates) == 0 {
		err = resources.Failed
		res.Complete = false
	}
	if len(res.Candidates) > 0 && err != nil {
		res.Complete = false
		switch resources.Reason(err) {
		case resources.Timeout, resources.NoMatch, resources.Failed:
			err = nil
		}
	}
	return res, err
}

func (e *Engine) exchange(ctx context.Context, cfg Config, q resources.Query, title string) (SearchResult, error) {
	conv, err := e.open(ctx, cfg)
	if err != nil {
		return SearchResult{}, err
	}
	defer conv.Close()
	e.mu.Lock()
	e.active = true
	e.snapshotLocked()
	e.state.Queries++
	e.last = e.now()
	e.mu.Unlock()
	// Persist quota before the external send, including calls with ambiguous outcomes.
	if err := e.persistQuota(ctx); err != nil {
		return SearchResult{}, resources.Failed
	}

	sent, err := conv.Send(ctx, title)
	if err != nil {
		return SearchResult{}, err
	}
	if sent <= 0 {
		return SearchResult{}, resources.Failed
	}
	out := []Candidate{}
	seen := map[string]bool{}
	var previous *Message
	var paginationKey string
	limit := NormalizeSearchLimit(q.Limit, DefaultSearchLimit)
	maxPages := NormalizeMaxPages(cfg.MaxPages)
	for page := 1; page <= maxPages; page++ {
		m, err := conv.Next(ctx, sent, previous)
		if err != nil {
			return SearchResult{Candidates: out, Complete: false}, err
		}
		if m.ID <= sent {
			return SearchResult{Candidates: out, Complete: false}, resources.Failed
		}
		if err := e.observe(ctx, cfg, m.Text); err != nil {
			if err == resources.NoMatch {
				if len(out) > 0 {
					return SearchResult{Candidates: out, Complete: true}, nil
				}
				return SearchResult{Candidates: nil, Complete: true}, resources.NoMatch
			}
			return SearchResult{Candidates: out, Complete: false}, err
		}
		if previous != nil && pageNumber.ReplaceAllString(m.Text, "") == pageNumber.ReplaceAllString(previous.Text, "") &&
			slices.Equal(m.Entities, previous.Entities) &&
			slices.Equal(resourceButtonURLs(m.Buttons), resourceButtonURLs(previous.Buttons)) {
			// Duplicate page content means pagination stalled or failed to advance to a new distinct page;
			// return collected items to the caller but NEVER mark Complete=true for search_cache.
			return SearchResult{Candidates: out, Complete: false}, nil
		}
		if declared := firstMatch(pageNumber, m.Text); declared != "" || previous != nil {
			n, _ := strconv.Atoi(declared)
			if n != page {
				return SearchResult{Candidates: out, Complete: false}, resources.Failed
			}
		}

		for _, c := range Parse(m, q, cfg.AllowPack, cfg.EnableMagnet) {
			key := c.Fingerprint()
			if key == "" || !seen[key] {
				out = append(out, c)
				if key != "" {
					seen[key] = true
				}
			}
			if len(out) >= limit {
				return SearchResult{Candidates: out, Complete: true}, nil
			}
		}
		if page >= maxPages {
			return SearchResult{Candidates: out, Complete: true}, nil
		}
		button, key, ok := nextButton(m, page)
		if !ok {
			if hasNextPageIndicator(m, page) {
				return SearchResult{Candidates: out, Complete: false}, nil
			}
			return SearchResult{Candidates: out, Complete: true}, nil
		}
		if paginationKey != "" && key != paginationKey {
			return SearchResult{Candidates: out, Complete: false}, nil
		}
		if err := conv.Click(ctx, m, button); err != nil {
			return SearchResult{Candidates: out, Complete: false}, err
		}
		paginationKey = key
		previous = &m
	}
	return SearchResult{Candidates: out, Complete: true}, nil
}

func hasNextPageIndicator(m Message, currentPage int) bool {
	for _, b := range m.Buttons {
		label := strings.Join(strings.Fields(strings.ReplaceAll(b.Text, "\uFE0F", "")), "")
		if strings.Contains(label, "下一页") || strings.Contains(label, "下页") {
			return true
		}
		if data := pageData.FindStringSubmatch(b.Data); data != nil {
			if n, err := strconv.Atoi(data[2]); err == nil && n > currentPage {
				return true
			}
		}
	}
	return false
}

func resourceButtonURLs(buttons []Button) []string {
	var out []string
	for _, b := range buttons {
		if b.URL != "" && hasResourceLink(b.URL) {
			out = append(out, b.URL)
		}
	}
	return out
}

func nextButton(m Message, page int) (Button, string, bool) {
	var found Button
	var key string
	pages := pageNumber.FindAllStringSubmatch(m.Text, -1)
	if len(pages) == 0 {
		return found, "", false
	}
	for _, match := range pages {
		number, _ := strconv.Atoi(match[1])
		if number != page {
			return found, "", false
		}
	}
	for _, b := range m.Buttons {
		label := strings.Join(strings.Fields(strings.ReplaceAll(b.Text, "\uFE0F", "")), "")
		if label != "下一页" && label != "➡下一页" {
			continue
		}
		data := pageData.FindStringSubmatch(b.Data)
		if key != "" || data == nil {
			return Button{}, "", false
		}
		n, _ := strconv.Atoi(data[2])
		if n != page+1 {
			return Button{}, "", false
		}
		found, key = b, data[1]
	}
	return found, key, key != ""
}

func (e *Engine) observe(ctx context.Context, cfg Config, text string) error {
	text = strings.TrimSpace(text)
	now := e.now().In(china)
	if match := remainingNotice.FindStringSubmatch(text); match != nil {
		left, _ := strconv.Atoi(match[1])
		e.mu.Lock()
		e.state.Remaining = &left
		e.mu.Unlock()
	}
	if reason := quotaNoticeReason(text); reason != "" {
		until := now.Add(quotaProbeInterval)
		if reason == resources.MonthlyQuotaExhausted {
			until = time.Date(now.Year(), now.Month()+1, 1, 0, 5, 0, 0, china)
		}
		e.block(until, reason)
		if e.logger != nil {
			e.logger.InfoContext(ctx, "Aiying quota backoff started", "backoff_reason", reason, "backoff_until", until,
				"notice", logx.UpstreamExcerpt(text, 100, cfg.AppHash, cfg.Session, cfg.Proxy))
		}
		return reason
	}
	if rateNotice.MatchString(text) {
		seconds, _ := strconv.Atoi(firstMatch(rateSeconds, text))
		if seconds <= 0 {
			seconds = int(quotaProbeInterval / time.Second)
		}
		e.block(now.Add(time.Duration(min(seconds, int(quotaProbeInterval/time.Second)))*time.Second), resources.RateLimited)
		return resources.RateLimited
	}
	if noResults.MatchString(text) && !hasResourceLink(text) {
		return resources.NoMatch
	}
	return nil
}
