package fbz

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
	"strconv"
	"strings"
	"time"
)

const maxHostBody = 4 << 20

var (
	cgnatPrefix              = netip.MustParsePrefix("100.64.0.0/10")
	broadcastIPv4            = netip.MustParseAddr("255.255.255.255")
	lookupNetIP              = net.DefaultResolver.LookupNetIP
	sharedLocalOnlyTransport = makeSafeTransport(false)
	sharedSafeHTTPSTransport = makeSafeTransport(true)
)

func isForbiddenIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsValid() ||
		ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip == broadcastIPv4 ||
		cgnatPrefix.Contains(ip)
}

func validateAddr(ip netip.Addr, allowPublic bool) error {
	ip = ip.Unmap()
	if isForbiddenIP(ip) {
		return errors.New("FBZ API target address is forbidden")
	}
	if !allowPublic && !(ip.IsLoopback() || ip.IsPrivate()) {
		return errors.New("FBZ API target requires loopback/private address or HTTPS")
	}
	return nil
}

func validBasePath(u *url.URL) bool {
	for _, s := range []string{u.Path, u.RawPath} {
		if strings.ContainsRune(s, '\\') || strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) != -1 {
			return false
		}
	}
	if u.Path == "" {
		return true
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func makeSafeTransport(allowPublic bool) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, errors.New("invalid FBZ API dial address")
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			ip = ip.Unmap()
			if err := validateAddr(ip, allowPublic); err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		ips, err := lookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("FBZ API host resolution failed")
		}
		validated := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			ip = ip.Unmap()
			if err := validateAddr(ip, allowPublic); err != nil {
				return nil, err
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
		return nil, lastErr
	}
	return tr
}

type ID string

func (id *ID) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		return json.Unmarshal(data, (*string)(id))
	}
	if _, err := strconv.ParseUint(string(data), 10, 64); err != nil {
		return errors.New("invalid FBZ ID")
	}
	*id = ID(data)
	return nil
}

type api struct {
	base   string
	token  string
	header string
	client *http.Client
}

func newAPI(base, token, header string, trusted bool) (api, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || strings.IndexFunc(base, func(r rune) bool { return r < 32 || r == 127 }) != -1 {
		return api{}, errors.New("invalid FBZ API configuration")
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(base, "#") ||
		!validBasePath(u) || strings.TrimSpace(token) == "" {
		return api{}, errors.New("invalid FBZ API configuration")
	}
	allowPublic := trusted && u.Scheme == "https"
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if err := validateAddr(ip, allowPublic); err != nil {
			return api{}, err
		}
	}
	transport := sharedLocalOnlyTransport
	if allowPublic {
		transport = sharedSafeHTTPSTransport
	}
	return api{base: base, token: token, header: header, client: &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (a api) json(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, reader)
	if err != nil {
		return errors.New("invalid FBZ API request")
	}
	req.Header.Set(a.header, a.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("FBZ API %s failed", method)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("FBZ API %s returned HTTP %d", method, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxHostBody+1))
	if err != nil || len(data) > maxHostBody {
		return errors.New("invalid FBZ API response size")
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("invalid FBZ API JSON response")
	}
	return nil
}

type HostAPI struct{ api }

// normalizeHostLoopbackBase rewrites unspecified bind hosts (0.0.0.0 / [::])
// injected by the local FBZ host process into explicit loopback addresses
// (127.0.0.1 / [::1]) while leaving all other URL components intact for strict
// validation in newAPI.
func normalizeHostLoopbackBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.IndexFunc(trimmed, func(r rune) bool { return r < 32 || r == 127 }) != -1 || strings.Contains(trimmed, "#") {
		return raw
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || (u.Scheme != "http" && u.Scheme != "https") {
		return raw
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil {
		return raw
	}
	ip = ip.Unmap()
	if !ip.IsUnspecified() {
		return raw
	}
	targetHost := "127.0.0.1"
	if ip.Is6() {
		targetHost = "::1"
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(targetHost, port)
	} else if ip.Is6() {
		u.Host = "[::1]"
	} else {
		u.Host = targetHost
	}
	return u.String()
}

func NewHostAPI(base, token string) (*HostAPI, error) {
	a, err := newAPI(normalizeHostLoopbackBase(base), token, "X-FBZ-Plugin-Token", false)
	if err != nil {
		return nil, err
	}
	return &HostAPI{api: a}, nil
}

func NewConfiguredHostAPI(base, token string) (*HostAPI, error) {
	a, err := newAPI(normalizeHostLoopbackBase(base), token, "X-FBZ-Plugin-Token", true)
	if err != nil {
		return nil, err
	}
	return &HostAPI{api: a}, nil
}

func (h *HostAPI) Config(ctx context.Context) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := h.json(ctx, http.MethodGet, "/api/plugin/config", nil, &fields); err != nil {
		return nil, err
	}
	if raw, ok := fields["values"]; ok {
		var values map[string]json.RawMessage
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, errors.New("invalid FBZ plugin config")
		}
		return values, nil
	}
	return fields, nil
}

func pathID(id string) string {
	// A full path segment must not resolve to a relative path when decoded by the host.
	if id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return ""
	}
	return url.PathEscape(id)
}

func (h *HostAPI) KV(ctx context.Context, key string, out any) error {
	if pathID(key) == "" {
		return errors.New("invalid FBZ KV key")
	}
	return h.json(ctx, http.MethodGet, "/api/plugin/kv/"+pathID(key), nil, out)
}

func (h *HostAPI) PutKV(ctx context.Context, key string, value any) error {
	if pathID(key) == "" {
		return errors.New("invalid FBZ KV key")
	}
	return h.json(ctx, http.MethodPut, "/api/plugin/kv/"+pathID(key), map[string]any{"value": value}, nil)
}

type Library struct {
	ID        ID     `json:"id"`
	LibraryID ID     `json:"libraryId"`
	Type      string `json:"type"`
}

type Item struct {
	ID           ID            `json:"id"`
	Type         string        `json:"type"`
	MediaType    string        `json:"mediaType"`
	TMDBID       ID            `json:"tmdbId"`
	ProviderIDs  map[string]ID `json:"providerIds"`
	SeriesID     ID            `json:"seriesId"`
	Title        string        `json:"title"`
	Name         string        `json:"name"`
	Season       *int          `json:"seasonNumber"`
	Episode      *int          `json:"episodeNumber"`
	ParentIndex  *int          `json:"parentIndexNumber"`
	Index        *int          `json:"indexNumber"`
	IsMissing    bool          `json:"isMissing"`
	LocationType string        `json:"locationType"`
}

func (i Item) TMDB() int {
	id := i.TMDBID
	for name, candidate := range i.ProviderIDs {
		if strings.EqualFold(name, "tmdb") {
			if id != "" && id != candidate {
				return 0
			}
			id = candidate
		}
	}
	value, _ := strconv.ParseInt(string(id), 10, 32)
	return int(value)
}

func (i Item) Kind() string {
	return strings.ToLower(choose(i.Type, i.MediaType))
}

func (i Item) Present() bool {
	return !i.IsMissing && !strings.EqualFold(i.LocationType, "Virtual")
}

func (i Item) EpisodeKey() (int, int, bool) {
	season, episode := i.Season, i.Episode
	if season == nil {
		season = i.ParentIndex
	}
	if episode == nil {
		episode = i.Index
	}
	if season == nil || episode == nil || *season < 0 || *episode < 1 {
		return 0, 0, false
	}
	return *season, *episode, true
}

type page[T any] struct {
	Items     []T    `json:"items"`
	Libraries []T    `json:"libraries"`
	Episodes  []T    `json:"episodes"`
	Next      string `json:"nextCursor"`
}

func (p *page[T]) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '[' {
		return json.Unmarshal(data, &p.Items)
	}
	type plain page[T]
	if err := json.Unmarshal(data, (*plain)(p)); err != nil {
		return err
	}
	if p.Items == nil {
		p.Items = p.Libraries
	}
	if p.Items == nil {
		p.Items = p.Episodes
	}
	if p.Items == nil {
		return errors.New("missing FBZ list")
	}
	return nil
}

func (h *HostAPI) Libraries(ctx context.Context) ([]Library, error) {
	var result page[Library]
	err := h.json(ctx, http.MethodGet, "/api/plugin/libraries", nil, &result)
	return result.Items, err
}

func (h *HostAPI) Items(ctx context.Context, libraryID, cursor string) ([]Item, string, error) {
	id := pathID(libraryID)
	if id == "" {
		return nil, "", errors.New("invalid FBZ library ID")
	}
	query := url.Values{"limit": {"200"}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var result page[Item]
	err := h.json(ctx, http.MethodGet, "/api/plugin/libraries/"+id+"/items?"+query.Encode(), nil, &result)
	return result.Items, result.Next, err
}

func (h *HostAPI) Item(ctx context.Context, id string) (Item, error) {
	if pathID(id) == "" {
		return Item{}, errors.New("invalid FBZ item ID")
	}
	var result struct {
		Item
		Wrapped *Item `json:"item"`
	}
	err := h.json(ctx, http.MethodGet, "/api/plugin/items/"+pathID(id), nil, &result)
	if result.Wrapped != nil {
		return *result.Wrapped, err
	}
	return result.Item, err
}

func (h *HostAPI) Notify(ctx context.Context, channel, title, message string) error {
	return h.json(ctx, http.MethodPost, "/api/plugin/notifications", map[string]string{
		"channel": channel, "title": title, "message": message,
	}, nil)
}
