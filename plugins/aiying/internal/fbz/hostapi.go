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
