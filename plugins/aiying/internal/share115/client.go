package share115

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL     = "https://webapi.115.com"
	defaultPageLimit   = 100
	defaultMaxRequests = 24
	defaultMaxDepth    = 8
	defaultMaxFiles    = 2000
	defaultMaxBody     = 4 << 20 // 4 MiB
	defaultTimeout     = 18 * time.Second
	defaultUserAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
)

var (
	ErrRateLimited     = errors.New("115 share snapshot rate limited")
	ErrShareInvalid    = errors.New("115 share link invalid or expired")
	ErrInvalidPasscode = errors.New("115 share passcode invalid")
	ErrUpstream        = errors.New("115 share upstream error")
)

var (
	reShareCode   = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)
	reReceiveCode = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	zeroPrefix    = netip.MustParsePrefix("0.0.0.0/8")
	broadcastIPv4 = netip.MustParseAddr("255.255.255.255")

	// lookupNetIP is injectable for unit tests only.
	lookupNetIP = net.DefaultResolver.LookupNetIP
	// sharedDirectTransport is the production direct transport with strict SSRF protection.
	sharedDirectTransport = makeSafeDirectTransport()
)

// File represents one file entry inside a 115 public share snapshot.
type File struct {
	FileID    string `json:"fileId"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Extension string `json:"extension"`
	SHA1      string `json:"sha1"`
}

// Snapshot holds the bounded file listing returned by 115 /share/snap.
type Snapshot struct {
	ShareTitle string
	ShareState int
	Files      []File
}

// Client queries 115's anonymous /share/snap endpoint without cookies.
type Client struct {
	baseURL      string
	httpClient   *http.Client
	pageLimit    int
	maxRequests  int
	maxDepth     int
	maxFiles     int
	maxBodyBytes int64
	timeout      time.Duration
}

// NewClient constructs a production 115 share snapshot client using direct
// connections (Proxy: nil), strict SSRF IP filtering, no redirects, and no cookies.
func NewClient() *Client {
	return &Client{
		baseURL: defaultBaseURL,
		httpClient: &http.Client{
			Transport: sharedDirectTransport,
			Timeout:   defaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		pageLimit:    defaultPageLimit,
		maxRequests:  defaultMaxRequests,
		maxDepth:     defaultMaxDepth,
		maxFiles:     defaultMaxFiles,
		maxBodyBytes: defaultMaxBody,
		timeout:      defaultTimeout,
	}
}

func isForbiddenPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsValid() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip == broadcastIPv4 ||
		cgnatPrefix.Contains(ip) ||
		zeroPrefix.Contains(ip) ||
		!ip.IsGlobalUnicast()
}

func makeSafeDirectTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid target address", ErrUpstream)
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			ip = ip.Unmap()
			if isForbiddenPublicIP(ip) {
				return nil, fmt.Errorf("%w: target address forbidden", ErrUpstream)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		ips, err := lookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("%w: host resolution failed", ErrUpstream)
		}
		validated := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			ip = ip.Unmap()
			if isForbiddenPublicIP(ip) {
				return nil, fmt.Errorf("%w: resolved target address forbidden", ErrUpstream)
			}
			validated = append(validated, ip)
		}
		var lastErr error
		for _, ip := range validated {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			return nil, fmt.Errorf("%w: dial failed", ErrUpstream)
		}
		return nil, fmt.Errorf("%w: dial failed", ErrUpstream)
	}
	return tr
}

// ExtractShareInfo extracts and validates share_code and receive_code from
// cached resource_cache fields (url, full_url, access_code).
func ExtractShareInfo(rawURL, fullURL, accessCode string) (shareCode, receiveCode string, err error) {
	code1, pwd1, ok1 := parse115URL(rawURL)
	code2, pwd2, ok2 := parse115URL(fullURL)

	switch {
	case ok1:
		shareCode = code1
	case ok2:
		shareCode = code2
	default:
		return "", "", ErrShareInvalid
	}

	receiveCode = strings.TrimSpace(accessCode)
	if receiveCode == "" {
		if pwd2 != "" {
			receiveCode = pwd2
		} else {
			receiveCode = pwd1
		}
	}
	if receiveCode != "" && !reReceiveCode.MatchString(receiveCode) {
		return "", "", ErrInvalidPasscode
	}
	return shareCode, receiveCode, nil
}

func parse115URL(raw string) (shareCode, receiveCode string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "115.com", "www.115.com", "115cdn.com", "www.115cdn.com", "anxia.com", "www.anxia.com":
	default:
		return "", "", false
	}
	if u.Port() != "" {
		return "", "", false
	}
	trimmedPath := strings.TrimSuffix(u.Path, "/")
	if !strings.HasPrefix(trimmedPath, "/s/") {
		return "", "", false
	}
	code := strings.TrimPrefix(trimmedPath, "/s/")
	if strings.Contains(code, "/") || !reShareCode.MatchString(code) {
		return "", "", false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return code, "", true
	}
	for _, key := range []string{"password", "pwd", "receive_code"} {
		for _, v := range q[key] {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if !reReceiveCode.MatchString(v) {
				return "", "", false
			}
			if receiveCode == "" {
				receiveCode = v
			}
		}
	}
	return code, receiveCode, true
}

// IsValidShareState reports whether a 115 share_state code indicates an active,
// usable public share (1 = normal).
func IsValidShareState(state int) bool {
	return state == 1
}

// InvalidShareStateMessage returns a concise user-facing message for non-valid
// 115 share_state values.
func InvalidShareStateMessage(state int) string {
	switch state {
	case 2:
		return "115 分享待审核，暂不可用"
	case 3:
		return "115 分享审核未通过，暂不可用"
	case 4:
		return "115 分享因违规已失效"
	case 5:
		return "115 分享已过期"
	case 6:
		return "115 分享已取消"
	case 7:
		return "115 分享已被禁止分享"
	default:
		return "115 分享链接已失效或不存在"
	}
}

// ShareStateLabel returns a concise human-readable label for a 115 share_state code.
func ShareStateLabel(state int) string {
	switch state {
	case 1:
		return "正常"
	case 0:
		return "已失效"
	case 2:
		return "待审核"
	case 3:
		return "未通过"
	case 4:
		return "违规"
	case 5:
		return "已过期"
	case 6:
		return "已取消"
	case 7:
		return "禁止分享"
	default:
		return "已失效"
	}
}

type queueNode struct {
	cid        string
	pathPrefix string
	depth      int
}

// Snapshot fetches the bounded file list of a 115 share link using anonymous
// GET /share/snap requests without any Cookie header.
func (c *Client) Snapshot(ctx context.Context, shareCode, receiveCode string) (Snapshot, error) {
	shareCode = strings.TrimSpace(shareCode)
	receiveCode = strings.TrimSpace(receiveCode)
	if !reShareCode.MatchString(shareCode) {
		return Snapshot{}, ErrShareInvalid
	}
	if receiveCode != "" && !reReceiveCode.MatchString(receiveCode) {
		return Snapshot{}, ErrInvalidPasscode
	}

	timeout := c.timeout
	if timeout <= 0 || timeout > defaultTimeout {
		timeout = defaultTimeout
	}
	opCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pageLimit := c.pageLimit
	if pageLimit <= 0 {
		pageLimit = defaultPageLimit
	}
	maxRequests := c.maxRequests
	if maxRequests <= 0 {
		maxRequests = defaultMaxRequests
	}
	maxDepth := c.maxDepth
	if maxDepth <= 0 {
		maxDepth = defaultMaxDepth
	}
	maxFiles := c.maxFiles
	if maxFiles <= 0 {
		maxFiles = defaultMaxFiles
	}

	queue := []queueNode{{cid: "0", pathPrefix: "", depth: 0}}
	visitedCIDs := map[string]bool{"0": true}
	files := make([]File, 0, 16)

	var shareTitle string
	shareState := 1
	shareMetaExtracted := false
	requests := 0

	for len(queue) > 0 && requests < maxRequests && len(files) < maxFiles {
		node := queue[0]
		queue = queue[1:]

		offset := 0
		for requests < maxRequests && len(files) < maxFiles {
			if err := opCtx.Err(); err != nil {
				return Snapshot{}, fmt.Errorf("%w: operation deadline exceeded", ErrUpstream)
			}
			requests++
			page, err := c.fetchSnapPage(opCtx, shareCode, receiveCode, node.cid, offset, pageLimit)
			if err != nil {
				return Snapshot{}, err
			}
			if !shareMetaExtracted {
				shareTitle = page.shareTitle
				shareState = page.shareState
				shareMetaExtracted = true
				if !IsValidShareState(shareState) {
					return Snapshot{
						ShareTitle: shareTitle,
						ShareState: shareState,
						Files:      []File{},
					}, nil
				}
			} else if !IsValidShareState(page.shareState) {
				// Share transitioned to non-valid state on a subsequent page or
				// subdirectory; discard collected files and fail as invalid share.
				return Snapshot{}, fmt.Errorf("%w: share_state=%d", ErrShareInvalid, page.shareState)
			}

			for _, raw := range page.list {
				name := strings.TrimSpace(firstNonEmpty(raw.N.String(), raw.FileName.String(), raw.Name.String()))
				if name == "" {
					continue
				}
				fullPath := name
				if node.pathPrefix != "" {
					fullPath = node.pathPrefix + "/" + name
				}
				fid := strings.TrimSpace(firstNonEmpty(raw.FID.String(), raw.FileID.String()))
				cid := strings.TrimSpace(firstNonEmpty(raw.CID.String(), raw.CategoryID.String()))
				sha := strings.ToLower(strings.TrimSpace(firstNonEmpty(raw.SHA.String(), raw.SHA1.String())))
				fc := strings.TrimSpace(raw.FC.String())

				isDir := raw.IsDir.Int64() == 1 ||
					raw.IsDirAlt.Int64() == 1 ||
					fc == "0" ||
					((fid == "" || fid == "0") && cid != "" && cid != "0" && sha == "")

				if isDir {
					if node.depth < maxDepth && cid != "" && cid != "0" && !visitedCIDs[cid] {
						visitedCIDs[cid] = true
						queue = append(queue, queueNode{
							cid:        cid,
							pathPrefix: fullPath,
							depth:      node.depth + 1,
						})
					}
					continue
				}

				if len(files) >= maxFiles {
					break
				}
				size := raw.S.Int64()
				if size == 0 {
					if v := raw.FileSize.Int64(); v > 0 {
						size = v
					} else if v := raw.Size.Int64(); v > 0 {
						size = v
					}
				}
				if size < 0 {
					size = 0
				}
				ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
				files = append(files, File{
					FileID:    fid,
					Name:      name,
					Path:      fullPath,
					Size:      size,
					Extension: ext,
					SHA1:      sha,
				})
			}

			if len(page.list) == 0 {
				break
			}
			offset += len(page.list)
			if page.total <= 0 || offset >= page.total {
				break
			}
		}
	}

	return Snapshot{
		ShareTitle: shareTitle,
		ShareState: shareState,
		Files:      files,
	}, nil
}

type parsedSnapPage struct {
	shareTitle string
	shareState int
	total      int
	list       []rawSnapItem
}

func (c *Client) fetchSnapPage(ctx context.Context, shareCode, receiveCode, cid string, offset, limit int) (parsedSnapPage, error) {
	base := strings.TrimRight(c.baseURL, "/")
	if base == "" {
		base = defaultBaseURL
	}
	params := url.Values{}
	params.Set("share_code", shareCode)
	params.Set("receive_code", receiveCode)
	params.Set("cid", cid)
	params.Set("offset", strconv.Itoa(offset))
	params.Set("limit", strconv.Itoa(limit))
	reqURL := base + "/share/snap?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return parsedSnapPage{}, fmt.Errorf("%w: build request failed", ErrUpstream)
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	// Never include receive_code in Referer.
	req.Header.Set("Referer", "https://115cdn.com/s/"+shareCode)

	hc := c.httpClient
	if hc == nil {
		hc = NewClient().httpClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return parsedSnapPage{}, fmt.Errorf("%w: request failed", ErrUpstream)
	}
	defer resp.Body.Close()

	if err := classifyHTTPStatus(resp.StatusCode); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return parsedSnapPage{}, err
	}

	maxBody := c.maxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxBody
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return parsedSnapPage{}, fmt.Errorf("%w: read body failed", ErrUpstream)
	}
	if int64(len(body)) > maxBody {
		return parsedSnapPage{}, fmt.Errorf("%w: response body exceeded limit", ErrUpstream)
	}

	var envelope rawSnapResponse
	if err := json.Unmarshal(body, &envelope); err != nil {
		return parsedSnapPage{}, fmt.Errorf("%w: invalid json response", ErrUpstream)
	}
	if !envelope.State.Bool() {
		return parsedSnapPage{}, classifySnapError(
			envelope.Errno.String(),
			envelope.Error.String(),
			envelope.Msg.String(),
			envelope.Message.String(),
		)
	}

	shareTitle := strings.TrimSpace(firstNonEmpty(envelope.Data.ShareInfo.ShareTitle.String(), envelope.Data.ShareTitle.String()))
	shareState := 1
	if envelope.Data.ShareInfo.ShareState.present {
		shareState = int(envelope.Data.ShareInfo.ShareState.Int64())
	} else if envelope.Data.ShareState.present {
		shareState = int(envelope.Data.ShareState.Int64())
	}
	total := int(envelope.Data.Count.Int64())
	if total <= 0 {
		total = int(envelope.Data.Total.Int64())
	}

	return parsedSnapPage{
		shareTitle: shareTitle,
		shareState: shareState,
		total:      total,
		list:       envelope.Data.List,
	}, nil
}

func classifyHTTPStatus(status int) error {
	if status >= 200 && status < 300 {
		return nil
	}
	if status == http.StatusTooManyRequests ||
		status == http.StatusForbidden ||
		status == http.StatusMethodNotAllowed ||
		status == http.StatusRequestTimeout ||
		status >= 500 {
		return fmt.Errorf("%w: http %d", ErrRateLimited, status)
	}
	if status == http.StatusNotFound || status == http.StatusGone {
		return fmt.Errorf("%w: http %d", ErrShareInvalid, status)
	}
	return fmt.Errorf("%w: http %d", ErrUpstream, status)
}

func classifySnapError(errno string, msgs ...string) error {
	errno = strings.TrimSpace(errno)
	parts := make([]string, 0, len(msgs)+1)
	if errno != "" {
		parts = append(parts, errno)
	}
	for _, m := range msgs {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	combinedLower := strings.ToLower(strings.Join(parts, " "))

	// 1. Rate limit / transient failure FIRST (priority order must not be reversed).
	if errno == "990001" || errno == "4100008" ||
		containsAny(combinedLower, "频繁", "限流", "繁忙", "验证", "请稍后", "timeout", "990001", "4100008") {
		return fmt.Errorf("%w: errno=%s", ErrRateLimited, safeErrno(errno))
	}

	// 2. Invalid / expired / cancelled share SECOND.
	switch errno {
	case "4100012", "4100013", "4100018", "4100024", "4100026":
		return fmt.Errorf("%w: errno=%s", ErrShareInvalid, safeErrno(errno))
	}
	if containsAny(combinedLower, "已取消", "不存在", "已失效", "已过期", "违规", "已删除") {
		return fmt.Errorf("%w: errno=%s", ErrShareInvalid, safeErrno(errno))
	}

	// 3. Invalid passcode THIRD.
	if containsAny(combinedLower, "访问码", "提取码", "密码") {
		return fmt.Errorf("%w: errno=%s", ErrInvalidPasscode, safeErrno(errno))
	}

	// 4. Everything else is upstream error (never misclassify as invalid share).
	return fmt.Errorf("%w: errno=%s", ErrUpstream, safeErrno(errno))
}

func safeErrno(errno string) string {
	for _, r := range errno {
		if (r < '0' || r > '9') && r != '-' {
			return "unknown"
		}
	}
	if errno == "" {
		return "0"
	}
	return errno
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

type rawSnapResponse struct {
	State   flexBool   `json:"state"`
	Errno   flexScalar `json:"errno"`
	Error   flexScalar `json:"error"`
	Msg     flexScalar `json:"msg"`
	Message flexScalar `json:"message"`
	Data    rawSnapData `json:"data"`
}

type rawSnapData struct {
	Count      flexScalar       `json:"count"`
	Total      flexScalar       `json:"total"`
	ShareTitle flexScalar       `json:"share_title"`
	ShareState flexScalar       `json:"share_state"`
	ShareInfo  rawSnapShareInfo `json:"shareinfo"`
	List       []rawSnapItem    `json:"list"`
}

func (d *rawSnapData) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		// 115 sometimes returns "data": "" or "data": [] on state=false.
		return nil
	}
	type alias rawSnapData
	var aux alias
	if err := json.Unmarshal(trimmed, &aux); err != nil {
		return err
	}
	*d = rawSnapData(aux)
	return nil
}

type rawSnapShareInfo struct {
	ShareTitle flexScalar `json:"share_title"`
	ShareState flexScalar `json:"share_state"`
}

func (s *rawSnapShareInfo) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '{' {
		return nil
	}
	type alias rawSnapShareInfo
	var aux alias
	if err := json.Unmarshal(trimmed, &aux); err != nil {
		return err
	}
	*s = rawSnapShareInfo(aux)
	return nil
}

type rawSnapItem struct {
	IsDir      flexScalar `json:"is_dir"`
	IsDirAlt   flexScalar `json:"isdir"`
	FC         flexScalar `json:"fc"`
	FID        flexScalar `json:"fid"`
	FileID     flexScalar `json:"file_id"`
	CID        flexScalar `json:"cid"`
	CategoryID flexScalar `json:"category_id"`
	N          flexScalar `json:"n"`
	FileName   flexScalar `json:"file_name"`
	Name       flexScalar `json:"name"`
	S          flexScalar `json:"s"`
	FileSize   flexScalar `json:"file_size"`
	Size       flexScalar `json:"size"`
	SHA        flexScalar `json:"sha"`
	SHA1       flexScalar `json:"sha1"`
}

type flexScalar struct {
	val     string
	present bool
}

func (f *flexScalar) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	f.present = true
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		f.val = s
		return nil
	case 't', 'f':
		var b bool
		if err := json.Unmarshal(trimmed, &b); err != nil {
			return err
		}
		if b {
			f.val = "1"
		} else {
			f.val = "0"
		}
		return nil
	default:
		var num json.Number
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&num); err != nil {
			return nil
		}
		f.val = num.String()
		return nil
	}
}

func (f flexScalar) String() string { return f.val }

func (f flexScalar) Int64() int64 {
	s := strings.TrimSpace(f.val)
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	if fv, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(fv)
	}
	return 0
}

type flexBool bool

func (f *flexBool) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	switch trimmed[0] {
	case 't', 'f':
		var b bool
		if err := json.Unmarshal(trimmed, &b); err != nil {
			return err
		}
		*f = flexBool(b)
		return nil
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.ToLower(strings.TrimSpace(s))
		*f = flexBool(s == "true" || s == "1")
		return nil
	default:
		var n int64
		if err := json.Unmarshal(trimmed, &n); err != nil {
			return err
		}
		*f = flexBool(n != 0)
		return nil
	}
}

func (f flexBool) Bool() bool { return bool(f) }
