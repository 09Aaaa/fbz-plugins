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
	DefaultSearchLimit         = 20
	MaxSearchLimit             = 50
	DefaultMaxPages            = 3
	MaxAllowedPages            = 20
	MinRemainingSearchDeadline = 6 * time.Second
)

var errInsufficientDeadline = errors.New("insufficient remaining search deadline")

type deadlineProviderKey struct{}

// WithDeadlineProvider attaches a dynamic deadline resolver (such as a
// singleflight group's latest-live-waiter deadline) to ctx.
func WithDeadlineProvider(ctx context.Context, fn func() (time.Time, bool)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, deadlineProviderKey{}, fn)
}

// LatestDeadline returns the effective deadline for ctx: when a dynamic
// deadline provider is attached, its result is capped by ctx.Deadline() so it
// never exceeds the underlying work context's hard deadline.
func LatestDeadline(ctx context.Context) (time.Time, bool) {
	if ctx == nil {
		return time.Time{}, false
	}
	hard, hasHard := ctx.Deadline()
	if fn, ok := ctx.Value(deadlineProviderKey{}).(func() (time.Time, bool)); ok && fn != nil {
		dyn, hasDyn := fn()
		if !hasDyn {
			return hard, hasHard
		}
		if hasHard && hard.Before(dyn) {
			return hard, true
		}
		return dyn, true
	}
	return hard, hasHard
}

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

// idempotentSender is implemented by conversations that support passing a
// caller-chosen Telegram RandomID so a retry after an ambiguous transport
// disconnect is deduplicated server-side with zero double quota charge.
type idempotentSender interface {
	SendWithRandomID(ctx context.Context, text string, randomID int64) (int32, error)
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

	startedAt := e.now()
	// Wait for the serialized search slot using parentCtx ONLY so queueing does
	// not consume cfg.Timeout before this search actually starts.
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	case <-parentCtx.Done():
		e.logSearchFailure(parentCtx, q, "queue", parentCtx.Err(), startedAt, e.now().Sub(startedAt))
		return SearchResult{}, parentCtx.Err()
	}
	if err := parentCtx.Err(); err != nil {
		e.logSearchFailure(parentCtx, q, "queue", err, startedAt, e.now().Sub(startedAt))
		return SearchResult{}, err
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
	waitCtx, waitCancel := context.WithCancel(parentCtx)
	e.cancel = waitCancel
	e.mu.Unlock()
	defer func() {
		waitCancel()
		e.mu.Lock()
		e.active, e.cancel = false, nil
		e.mu.Unlock()
	}()
	if retryPersist {
		if err := e.persistQuota(waitCtx); err != nil {
			e.logSearchFailure(parentCtx, q, "quota_persist", resources.Failed, startedAt, e.now().Sub(startedAt))
			return SearchResult{}, resources.Failed
		}
	}
	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-waitCtx.Done():
			e.mu.Lock()
			closed := e.closed
			e.mu.Unlock()
			if closed {
				return SearchResult{}, resources.Disabled
			}
			e.logSearchFailure(parentCtx, q, "min_interval", waitCtx.Err(), startedAt, e.now().Sub(startedAt))
			return SearchResult{}, waitCtx.Err()
		case <-timer.C:
		}
	}
	queueElapsed := e.now().Sub(startedAt)
	if err := waitCtx.Err(); err != nil {
		e.mu.Lock()
		closed := e.closed
		e.mu.Unlock()
		if closed {
			return SearchResult{}, resources.Disabled
		}
		e.logSearchFailure(parentCtx, q, "min_interval", err, startedAt, queueElapsed)
		return SearchResult{}, err
	}
	// Guard against starting a TG search that cannot finish within the remaining
	// live caller HTTP deadline (< 6s), avoiding burning Bot quota on doomed queries.
	if err := checkRemainingDeadline(parentCtx); err != nil {
		e.logSearchFailure(parentCtx, q, "deadline_guard", err, startedAt, queueElapsed)
		return SearchResult{}, context.DeadlineExceeded
	}

	// Start search_timeout_seconds ONLY after acquiring e.slot and finishing min_interval_seconds.
	ctx, cancel := context.WithTimeout(parentCtx, cfg.Timeout)
	defer cancel()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return SearchResult{}, resources.Disabled
	}
	e.cancel = cancel
	e.mu.Unlock()

	res, stage, err, rolledBack := e.exchange(ctx, parentCtx, cfg, q, title)
	if errors.Is(err, errInsufficientDeadline) {
		if rolledBack {
			acctTimeout := 2 * time.Second
			if parentDeadline, ok := LatestDeadline(parentCtx); ok {
				if rem := time.Until(parentDeadline); rem > 0 {
					acctTimeout = max(min(acctTimeout, rem), 500*time.Millisecond)
				} else {
					acctTimeout = 500 * time.Millisecond
				}
			}
			accountingCtx, done := context.WithTimeout(context.WithoutCancel(parentCtx), acctTimeout)
			_ = e.persistQuota(accountingCtx)
			done()
		}
		e.logSearchFailure(parentCtx, q, stage, err, startedAt, queueElapsed)
		return SearchResult{}, context.DeadlineExceeded
	}
	var flood FloodWait
	if errors.As(err, &flood) {
		e.block(e.now().Add(time.Duration(flood)), resources.RateLimited)
		err = resources.RateLimited
		res.Complete = false
	}
	acctTimeout := 2 * time.Second
	if parentDeadline, ok := LatestDeadline(parentCtx); ok {
		if rem := time.Until(parentDeadline); rem > 0 {
			acctTimeout = max(min(acctTimeout, rem), 500*time.Millisecond)
		} else {
			acctTimeout = 500 * time.Millisecond
		}
	}
	accountingCtx, done := context.WithTimeout(context.WithoutCancel(parentCtx), acctTimeout)
	defer done()
	if saveErr := e.persistQuota(accountingCtx); saveErr != nil && err == nil && len(res.Candidates) == 0 {
		err = resources.Failed
		stage = "quota_persist"
		res.Complete = false
	}
	if len(res.Candidates) > 0 && err != nil {
		res.Complete = false
		switch resources.Reason(err) {
		case resources.Timeout, resources.NoMatch, resources.Failed:
			err = nil
		}
	}
	if err != nil {
		code := resources.Reason(err)
		// QuotaExhausted & MonthlyQuotaExhausted are already logged by observe().
		if code != resources.NoMatch && code != resources.Disabled &&
			code != resources.QuotaExhausted && code != resources.MonthlyQuotaExhausted {
			e.logSearchFailure(parentCtx, q, stage, err, startedAt, queueElapsed)
		}
	}
	return res, err
}

func (e *Engine) logSearchFailure(ctx context.Context, q resources.Query, stage string, err error, startedAt time.Time, queueElapsed time.Duration) {
	if e.logger == nil || err == nil {
		return
	}
	if stage == "" {
		stage = "exchange"
	}
	elapsed := e.now().Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	if queueElapsed < 0 {
		queueElapsed = 0
	}
	e.logger.WarnContext(ctx, "Aiying Telegram search failed",
		"stage", stage,
		"error_code", string(resources.Reason(err)),
		"reason", safeSearchFailureReason(err),
		"queue_ms", queueElapsed.Milliseconds(),
		"elapsed_ms", elapsed.Milliseconds(),
		"media_type", q.MediaType,
		"tmdb_id", q.TMDBID,
	)
}

func safeSearchFailureReason(err error) string {
	switch {
	case errors.Is(err, errInsufficientDeadline):
		return "insufficient_remaining_deadline"
	case errors.Is(err, context.DeadlineExceeded):
		return "context_deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "context_canceled"
	case isTransientTransportError(err):
		return transientErrorCategory(err)
	case errors.Is(err, resources.Unauthorized):
		return "unauthorized"
	case errors.Is(err, resources.RateLimited):
		return "rate_limited"
	default:
		var flood FloodWait
		if errors.As(err, &flood) {
			return "flood_wait"
		}
		return string(resources.Reason(err))
	}
}

func checkRemainingDeadline(parentCtx context.Context) error {
	if deadline, ok := LatestDeadline(parentCtx); ok {
		if time.Until(deadline) < MinRemainingSearchDeadline {
			return errInsufficientDeadline
		}
	}
	return nil
}

func (e *Engine) exchange(ctx context.Context, parentCtx context.Context, cfg Config, q resources.Query, title string) (SearchResult, string, error, bool) {
	conv, err := e.open(ctx, cfg)
	if err != nil {
		return SearchResult{}, "open", err, false
	}
	closeConv := func() {
		if conv != nil {
			conv.Close()
			conv = nil
		}
	}
	defer func() { closeConv() }()

	// Node (b): Re-verify live caller HTTP deadline AFTER Open() returns and
	// BEFORE quota accounting or Send() so a slow dial/handshake never burns
	// Bot quota on a query with < 6s left.
	if err := checkRemainingDeadline(parentCtx); err != nil {
		return SearchResult{}, "open_deadline_guard", err, false
	}

	randomID, err := newSendRandomID()
	if err != nil {
		return SearchResult{}, "send", resources.Failed, false
	}

	e.mu.Lock()
	e.active = true
	e.snapshotLocked()
	prevDay := e.state.Day
	prevLast := e.last
	e.state.Queries++
	e.last = e.now()
	e.mu.Unlock()

	rolledBack := false
	rollbackPreAccounting := func() {
		e.mu.Lock()
		if e.state.Day == prevDay && e.state.Queries > 0 {
			e.state.Queries--
		}
		e.last = prevLast
		e.mu.Unlock()
		rolledBack = true
	}

	// Persist quota before the external send, including calls with ambiguous outcomes.
	if err := e.persistQuota(ctx); err != nil {
		rollbackPreAccounting()
		return SearchResult{}, "quota_persist", resources.Failed, rolledBack
	}

	// Node (b2): Re-verify live caller HTTP deadline AFTER pre-send quota
	// persistence and BEFORE initial Send() so a slow SQLite write never sends
	// a query when < 6s remains, rolling back persisted pre-accounting.
	if err := checkRemainingDeadline(parentCtx); err != nil {
		rollbackPreAccounting()
		return SearchResult{}, "persist_deadline_guard", err, rolledBack
	}

	sendOnce := func(c Conversation) (int32, bool, error) {
		if idem, ok := c.(idempotentSender); ok {
			id, sendErr := idem.SendWithRandomID(ctx, title, randomID)
			return id, true, sendErr
		}
		id, sendErr := c.Send(ctx, title)
		return id, false, sendErr
	}

	sent, usedIdemID, err := sendOnce(conv)
	provenUnsent := sent == 0 && isConfirmedUnsent(err)
	// Never retry if msgID > 0 (even if accompanied by an error/EOF) or on Unauthorized.
	// When msgID == 0 and a transient transport error occurs, ONLY retry once if:
	// (a) the same Telegram RandomID can be reused for server-side deduplication, OR
	// (b) the error is proven to be a pre-send disconnect before any bytes left.
	if err != nil && sent == 0 && !errors.Is(err, resources.Unauthorized) && isTransientTransportError(err) && ctx.Err() == nil &&
		(usedIdemID || errors.Is(err, ErrPreSendDisconnected)) {
		if e.logger != nil {
			e.logger.WarnContext(ctx, "Aiying Telegram send hit transient transport error; reconnecting for single retry",
				"stage", "send",
				"reason", transientErrorCategory(err),
				"media_type", q.MediaType,
				"tmdb_id", q.TMDBID,
			)
		}
		closeConv()
		conv, err = e.open(ctx, cfg)
		if err != nil {
			if provenUnsent {
				rollbackPreAccounting()
			}
			return SearchResult{}, "send_retry_open", err, rolledBack
		}
		// Node (c): Re-verify live caller HTTP deadline AFTER reconnect Open()
		// and BEFORE retry Send(); undo pre-accounting if proven unsent.
		if dlErr := checkRemainingDeadline(parentCtx); dlErr != nil {
			if provenUnsent {
				rollbackPreAccounting()
			}
			return SearchResult{}, "retry_deadline_guard", dlErr, rolledBack
		}
		if usedIdemID {
			if idem, ok := conv.(idempotentSender); ok {
				sent, err = idem.SendWithRandomID(ctx, title, randomID)
			} else {
				if provenUnsent {
					rollbackPreAccounting()
				}
				return SearchResult{}, "send_retry", resources.Failed, rolledBack
			}
		} else {
			sent, err = conv.Send(ctx, title)
		}
		if err != nil {
			if provenUnsent && sent == 0 && isConfirmedUnsent(err) {
				rollbackPreAccounting()
			}
			return SearchResult{}, "send_retry", err, rolledBack
		}
	} else if err != nil {
		if provenUnsent {
			rollbackPreAccounting()
		}
		return SearchResult{}, "send", err, rolledBack
	}
	if sent <= 0 {
		return SearchResult{}, "send", resources.Failed, false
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
			return SearchResult{Candidates: out, Complete: false}, "next", err, false
		}
		if m.ID <= sent {
			return SearchResult{Candidates: out, Complete: false}, "next", resources.Failed, false
		}
		if err := e.observe(ctx, cfg, m.Text); err != nil {
			if err == resources.NoMatch {
				if len(out) > 0 {
					return SearchResult{Candidates: out, Complete: true}, "", nil, false
				}
				return SearchResult{Candidates: nil, Complete: true}, "next", resources.NoMatch, false
			}
			return SearchResult{Candidates: out, Complete: false}, "next", err, false
		}
		if previous != nil && pageNumber.ReplaceAllString(m.Text, "") == pageNumber.ReplaceAllString(previous.Text, "") &&
			slices.Equal(m.Entities, previous.Entities) &&
			slices.Equal(resourceButtonURLs(m.Buttons), resourceButtonURLs(previous.Buttons)) {
			// Duplicate page content means pagination stalled or failed to advance to a new distinct page;
			// return collected items to the caller but NEVER mark Complete=true for search_cache.
			return SearchResult{Candidates: out, Complete: false}, "", nil, false
		}
		if declared := firstMatch(pageNumber, m.Text); declared != "" || previous != nil {
			n, _ := strconv.Atoi(declared)
			if n != page {
				return SearchResult{Candidates: out, Complete: false}, "next", resources.Failed, false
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
				return SearchResult{Candidates: out, Complete: true}, "", nil, false
			}
		}
		if page >= maxPages {
			return SearchResult{Candidates: out, Complete: true}, "", nil, false
		}
		button, key, ok := nextButton(m, page)
		if !ok {
			if hasNextPageIndicator(m, page) {
				return SearchResult{Candidates: out, Complete: false}, "", nil, false
			}
			return SearchResult{Candidates: out, Complete: true}, "", nil, false
		}
		if paginationKey != "" && key != paginationKey {
			return SearchResult{Candidates: out, Complete: false}, "", nil, false
		}
		if err := conv.Click(ctx, m, button); err != nil {
			return SearchResult{Candidates: out, Complete: false}, "click", err, false
		}
		paginationKey = key
		previous = &m
	}
	return SearchResult{Candidates: out, Complete: true}, "", nil, false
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
