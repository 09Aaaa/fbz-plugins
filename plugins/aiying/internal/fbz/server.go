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
	ReadOnly       bool
	DryRun         bool
}

type Handler func(context.Context, Invocation) (any, error)

type Envelope struct {
	PluginID       string          `json:"pluginId"`
	Handler        string          `json:"handler"`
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

		hasSigHeader := r.Header.Get("X-FBZ-Plugin-Signature") != "" ||
			r.Header.Get("X-FBZ-Plugin-Signature-Version") != "" ||
			r.Header.Get("X-FBZ-Plugin-Signature-Timestamp") != "" ||
			r.Header.Get("X-FBZ-Plugin-Body-SHA256") != ""
		hasSecretHeader := r.Header.Get("X-FBZ-Plugin-Secret") != ""

		if pluginSecret == "" && sigSecret == "" {
			if hasSigHeader {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		} else {
			if hasSigHeader {
				now := time.Now()
				sigOK := sigSecret != "" && verifyDispatchSignature(sigSecret, raw, r.Header, now)
				if !sigOK && pluginSecret != "" && pluginSecret != sigSecret {
					sigOK = verifyDispatchSignature(pluginSecret, raw, r.Header, now)
				}
				if !sigOK {
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
			} else if pluginSecret == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if pluginSecret != "" && (!hasSigHeader || hasSecretHeader) {
				if !equalSecret(pluginSecret, r.Header.Get("X-FBZ-Plugin-Secret")) {
					writeError(w, http.StatusUnauthorized, "unauthorized")
					return
				}
			}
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
		if headerID := r.Header.Get("X-FBZ-Plugin-Id"); headerID != "" && headerID != PluginID {
			writeError(w, http.StatusBadRequest, "invalid_plugin")
			return
		}
		handler := choose(e.Handler, eventHandlers[e.HookEvent])
		switch handler {
		case "aiying.action":
		default:
			writeError(w, http.StatusNotFound, "handler_not_found")
			return
		}
		call := Invocation{
			Handler: handler, Event: e.HookEvent, Config: e.Config,
			IdempotencyKey: choose(e.IdempotencyKey, r.Header.Get("X-FBZ-Plugin-Idempotency-Key")),
			DryRun:         e.DryRun, ReadOnly: e.ReadOnly,
		}
		for _, candidate := range []json.RawMessage{e.Request, e.Source.Payload, e.Payload} {
			value := bytes.TrimSpace(candidate)
			if len(value) == 0 || bytes.Equal(value, []byte("null")) {
				continue
			}
			if len(call.Payload) == 0 || bytes.Equal(bytes.TrimSpace(call.Payload), []byte("{}")) {
				call.Payload = value
			}
			var flags struct{ DryRun, ReadOnly bool }
			if json.Unmarshal(value, &flags) == nil {
				call.DryRun = call.DryRun || flags.DryRun
				call.ReadOnly = call.ReadOnly || flags.ReadOnly
			}
		}
		if token := choose(r.Header.Get("X-FBZ-Plugin-Token"), e.HostToken); token != "" {
			if hostBase != "" {
				call.Host, err = NewConfiguredHostAPI(hostBase, token)
			} else {
				call.Host, err = NewHostAPI(choose(e.HostBaseURL, r.Header.Get("X-FBZ-Host-Base-Url")), token)
			}
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_host_api")
				return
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
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
	if headers.Get("X-FBZ-Plugin-Signature-Version") != "v1" {
		return false
	}
	if headers.Get("X-FBZ-Plugin-Id") != PluginID {
		return false
	}
	ts := headers.Get("X-FBZ-Plugin-Signature-Timestamp")
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || !timestampPattern.MatchString(ts) || unix < now.Unix()-300 || unix > now.Unix()+300 {
		return false
	}
	digest := sha256.Sum256(raw)
	supplied, err := hex.DecodeString(headers.Get("X-FBZ-Plugin-Body-SHA256"))
	if err != nil || subtle.ConstantTimeCompare(digest[:], supplied) != 1 {
		return false
	}
	signature := strings.ToLower(headers.Get("X-FBZ-Plugin-Signature"))
	if !strings.HasPrefix(signature, "sha256=") {
		return false
	}
	auth, err := hex.DecodeString(strings.TrimPrefix(signature, "sha256="))
	if err != nil {
		return false
	}
	msg := strings.Join([]string{"v1", ts, PluginID, headers.Get("X-FBZ-Plugin-Idempotency-Key"), hex.EncodeToString(digest[:])}, "\n")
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
