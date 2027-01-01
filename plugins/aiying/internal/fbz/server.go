package fbz

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const PluginID = "dev.09a.aiying"
const maxHookBody = 2 << 20

type ServerOptions struct {
	PluginSecret        string
	SigSecret           string
	HostBaseURL         string
	AllowInsecureNoAuth bool
}

type Invocation struct {
	Handler        string
	Event          string
	IdempotencyKey string
	Payload        json.RawMessage
	Config         map[string]json.RawMessage
	Host           *HostAPI
	HostResolver   func() (*HostAPI, error)
	ReadOnly       bool
	DryRun         bool
}

// ResolveHost returns the pre-injected HostAPI or lazily constructs one using
// the request's token and host base URL. Returns (nil, nil) if no host token
// was provided.
func (i Invocation) ResolveHost() (*HostAPI, error) {
	if i.Host != nil {
		return i.Host, nil
	}
	if i.HostResolver == nil {
		return nil, nil
	}
	return i.HostResolver()
}

type Handler func(context.Context, Invocation) (any, error)

type Envelope struct {
	PluginID       string          `json:"pluginId"`
	Handler        string          `json:"handler"`
	Event          string          `json:"event"`
	HookEvent      string          `json:"hookEvent"`
	IdempotencyKey string          `json:"idempotencyKey"`
	HostBaseURL    string          `json:"hostBaseUrl"`
	HostToken      string          `json:"hostToken"`
	Request        json.RawMessage `json:"request"`
	Payload        json.RawMessage `json:"payload"`
	Source         struct {
		Payload json.RawMessage `json:"payload"`
	} `json:"source"`
	Config   map[string]json.RawMessage `json:"config"`
	ReadOnly bool                       `json:"readOnly"`
	DryRun   bool                       `json:"dryRun"`
}

var eventHandlers = map[string]string{
	"resource.source.action": "aiying.action",
}

func singleHeader(h http.Header, name string) (value string, present bool, valid bool) {
	vals, ok := h[http.CanonicalHeaderKey(name)]
	if !ok {
		return "", false, true
	}
	if len(vals) != 1 {
		return "", true, false
	}
	v := strings.TrimSpace(vals[0])
	if v == "" {
		return "", true, false
	}
	return v, true, true
}

func optionalSingleHeader(h http.Header, name string) (value string, present bool, valid bool) {
	vals, ok := h[http.CanonicalHeaderKey(name)]
	if !ok {
		return "", false, true
	}
	if len(vals) != 1 {
		return "", true, false
	}
	return strings.TrimSpace(vals[0]), true, true
}

func NewServer(opts ServerOptions, dispatch Handler) http.Handler {
	pluginSecret := strings.TrimSpace(opts.PluginSecret)
	sigSecret := strings.TrimSpace(opts.SigSecret)
	if sigSecret == "" {
		sigSecret = pluginSecret
	}
	hostBase := strings.TrimSpace(opts.HostBaseURL)

	handleHook := func(w http.ResponseWriter, r *http.Request) {
		if pluginSecret == "" && sigSecret == "" {
			if !opts.AllowInsecureNoAuth {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if r.Header.Get("Origin") != "" || strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
				writeError(w, http.StatusForbidden, "cross_origin_forbidden")
				return
			}
		}

		mediaType, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaErr != nil || !strings.EqualFold(mediaType, "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type")
			return
		}

		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHookBody))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
			} else {
				writeError(w, http.StatusBadRequest, "invalid_body")
			}
			return
		}

		_, hasSig, sigHdrValid := singleHeader(r.Header, "X-FBZ-Plugin-Signature")
		_, hasVer, verHdrValid := singleHeader(r.Header, "X-FBZ-Plugin-Signature-Version")
		_, hasTS, tsHdrValid := singleHeader(r.Header, "X-FBZ-Plugin-Signature-Timestamp")
		_, hasBodySha, bodyShaHdrValid := singleHeader(r.Header, "X-FBZ-Plugin-Body-SHA256")
		secretVal, hasSecretHeader, secretHdrValid := singleHeader(r.Header, "X-FBZ-Plugin-Secret")
		headerID, hasHeaderID, headerIDValid := singleHeader(r.Header, "X-FBZ-Plugin-Id")
		headerIdem, _, headerIdemValid := optionalSingleHeader(r.Header, "X-FBZ-Plugin-Idempotency-Key")

		hasSigHeader := hasSig || hasVer || hasTS || hasBodySha
		sigHeadersWellFormed := sigHdrValid && verHdrValid && tsHdrValid && bodyShaHdrValid && headerIdemValid

		if pluginSecret == "" && sigSecret == "" {
			if hasSigHeader || hasSecretHeader {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		} else {
			// Whenever X-FBZ-Plugin-Secret is present, validate it unconditionally
			// (even when valid HMAC headers are present or only SigSecret is configured).
			if hasSecretHeader {
				if pluginSecret == "" || !secretHdrValid || !equalSecret(pluginSecret, secretVal) {
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
			}
			if hasSigHeader {
				if !sigHeadersWellFormed || (hasHeaderID && !headerIDValid) {
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
				now := time.Now()
				sigOK := sigSecret != "" && verifyDispatchSignature(sigSecret, raw, r.Header, now)
				if !sigOK && pluginSecret != "" && pluginSecret != sigSecret {
					sigOK = verifyDispatchSignature(pluginSecret, raw, r.Header, now)
				}
				if !sigOK {
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
			} else if !hasSecretHeader {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}

		if hasHeaderID && (!headerIDValid || headerID != PluginID) {
			writeError(w, http.StatusBadRequest, "invalid_plugin")
			return
		}

		var e Envelope
		if raw = bytes.TrimSpace(raw); len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &e) != nil {
			writeError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		if e.PluginID != "" && e.PluginID != PluginID {
			writeError(w, http.StatusBadRequest, "invalid_plugin")
			return
		}
		topEvent := strings.TrimSpace(e.Event)
		topHookEvent := strings.TrimSpace(e.HookEvent)
		if topEvent != "" && topHookEvent != "" && topEvent != topHookEvent {
			writeError(w, http.StatusBadRequest, "invalid_event")
			return
		}
		eventName := choose(topHookEvent, topEvent)
		handler := choose(strings.TrimSpace(e.Handler), eventHandlers[eventName])
		switch handler {
		case "aiying.action":
		default:
			writeError(w, http.StatusNotFound, "handler_not_found")
			return
		}
		call := Invocation{
			Handler:        handler,
			Event:          eventName,
			Config:         e.Config,
			IdempotencyKey: choose(strings.TrimSpace(e.IdempotencyKey), headerIdem),
			DryRun:         e.DryRun,
			ReadOnly:       e.ReadOnly,
		}
		for _, candidate := range []json.RawMessage{e.Request, e.Source.Payload, e.Payload} {
			value := bytes.TrimSpace(candidate)
			if len(value) == 0 || bytes.Equal(value, []byte("null")) {
				continue
			}
			if len(call.Payload) == 0 || bytes.Equal(bytes.TrimSpace(call.Payload), []byte("{}")) {
				call.Payload = value
			}
			var flags struct {
				DryRun   bool `json:"dryRun"`
				ReadOnly bool `json:"readOnly"`
				Payload  struct {
					DryRun   bool `json:"dryRun"`
					ReadOnly bool `json:"readOnly"`
				} `json:"payload"`
			}
			if json.Unmarshal(value, &flags) == nil {
				call.DryRun = call.DryRun || flags.DryRun || flags.Payload.DryRun
				call.ReadOnly = call.ReadOnly || flags.ReadOnly || flags.Payload.ReadOnly
			}
		}
		if token := choose(strings.TrimSpace(r.Header.Get("X-FBZ-Plugin-Token")), strings.TrimSpace(e.HostToken)); token != "" {
			reqHostBase := choose(strings.TrimSpace(e.HostBaseURL), strings.TrimSpace(r.Header.Get("X-FBZ-Host-Base-Url")))
			call.HostResolver = func() (*HostAPI, error) {
				if hostBase != "" {
					return NewConfiguredHostAPI(hostBase, token)
				}
				return NewHostAPI(reqHostBase, token)
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 28*time.Second)
		defer cancel()
		result, err := dispatch(ctx, call)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "processing_unavailable")
			return
		}
		if result == nil {
			result = map[string]bool{"ok": true}
		}
		writeJSON(w, http.StatusOK, result)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pluginId": PluginID})
	})
	mux.HandleFunc("POST /dispatch", handleHook)
	mux.HandleFunc("POST /hook", handleHook)
	return mux
}

func choose(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func EnsureLoopback(bind string) (string, error) {
	if bind == "" {
		bind = "127.0.0.1:19210"
	}
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return "", errors.New("FBZ_PLUGIN_BIND must contain a loopback host and numeric port")
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	number, err := strconv.ParseUint(port, 10, 16)
	if ip == nil || !ip.IsLoopback() || err != nil {
		return "", errors.New("FBZ_PLUGIN_BIND must contain a loopback host and numeric port")
	}
	return net.JoinHostPort(ip.String(), strconv.FormatUint(number, 10)), nil
}

func equalSecret(expected, provided string) bool {
	a, b := sha256.Sum256([]byte(expected)), sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

var timestampPattern = regexp.MustCompile(`^-?[0-9]+$`)

func verifyDispatchSignature(secret string, raw []byte, headers http.Header, now time.Time) bool {
	ver, hasVer, verOK := singleHeader(headers, "X-FBZ-Plugin-Signature-Version")
	if !hasVer || !verOK || ver != "v1" {
		return false
	}
	pluginID, hasID, idOK := singleHeader(headers, "X-FBZ-Plugin-Id")
	if !hasID || !idOK || pluginID != PluginID {
		return false
	}
	ts, hasTS, tsOK := singleHeader(headers, "X-FBZ-Plugin-Signature-Timestamp")
	if !hasTS || !tsOK {
		return false
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || !timestampPattern.MatchString(ts) || unix < now.Unix()-300 || unix > now.Unix()+300 {
		return false
	}
	bodyHex, hasBodyHex, bodyHexOK := singleHeader(headers, "X-FBZ-Plugin-Body-SHA256")
	if !hasBodyHex || !bodyHexOK || len(bodyHex) != 64 {
		return false
	}
	digest := sha256.Sum256(raw)
	supplied, err := hex.DecodeString(bodyHex)
	if err != nil || len(supplied) != 32 || subtle.ConstantTimeCompare(digest[:], supplied) != 1 {
		return false
	}
	sigVal, hasSig, sigOK := singleHeader(headers, "X-FBZ-Plugin-Signature")
	if !hasSig || !sigOK {
		return false
	}
	// Accept optional single "sha256=" prefix or raw 64-char hex digest.
	if len(sigVal) >= 7 && strings.EqualFold(sigVal[:7], "sha256=") {
		sigVal = sigVal[7:]
	}
	if len(sigVal) != 64 {
		return false
	}
	auth, err := hex.DecodeString(sigVal)
	if err != nil || len(auth) != 32 {
		return false
	}
	idem, _, idemOK := optionalSingleHeader(headers, "X-FBZ-Plugin-Idempotency-Key")
	if !idemOK {
		return false
	}
	msg := strings.Join([]string{"v1", ts, PluginID, idem, hex.EncodeToString(digest[:])}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = io.WriteString(mac, msg)
	return hmac.Equal(mac.Sum(nil), auth)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": code})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
