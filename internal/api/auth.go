package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Cnkore007/Linyan/internal/core"
	"github.com/Cnkore007/Linyan/internal/store"
)

// AuthConfig controls desktop loopback and paired-remote access enforcement.
type AuthConfig struct {
	AllowRemote  bool
	PairingCode  string
	DesktopToken string
}

// IsLoopbackAddr returns true only when host:port resolves to a loopback host.
func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func generateDeviceToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ly_dev_" + hex.EncodeToString(b), nil
}

// SetAuthConfig configures remote pairing authentication on the server.
func (s *Server) SetAuthConfig(cfg AuthConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authCfg = cfg
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		cfg := s.authCfg
		s.mu.Unlock()

		// Public endpoints permitted prior to pairing.
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/health" || r.URL.Path == "/api/devices/pair" {
			next.ServeHTTP(w, r)
			return
		}
		if !cfg.AllowRemote && cfg.DesktopToken == "" {
			next.ServeHTTP(w, r)
			return
		}

		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if cfg.DesktopToken != "" && IsLoopbackAddr(r.RemoteAddr) &&
			subtle.ConstantTimeCompare([]byte(hdr), []byte("Bearer "+cfg.DesktopToken)) == 1 {
			w.Header().Set("X-Linyan-Desktop-Authenticated", "1")
			next.ServeHTTP(w, r)
			return
		}
		if !cfg.AllowRemote {
			writeErr(w, http.StatusUnauthorized, "本机桌面模式要求有效的桌面令牌")
			return
		}
		if !strings.HasPrefix(hdr, "Bearer ") {
			writeErr(w, http.StatusUnauthorized, "远程模式要求有效的设备配对令牌")
			return
		}
		tok := strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
		if tok == "" {
			writeErr(w, http.StatusUnauthorized, "缺少设备令牌")
			return
		}
		dev, err := s.store.LookupDeviceByTokenHash(r.Context(), hashToken(tok))
		if err != nil || dev == nil {
			writeErr(w, http.StatusUnauthorized, "设备令牌无效或已吊销")
			return
		}
		dev.LastSeenAt = time.Now().UTC()
		_ = s.store.UpsertPairedDevice(r.Context(), *dev)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handlePairDevice(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PairingCode string   `json:"pairing_code"`
		Name        string   `json:"name"`
		Scopes      []string `json:"scopes"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	expected := s.authCfg.PairingCode
	s.mu.Unlock()

	if expected == "" {
		writeErr(w, http.StatusForbidden, "当前未开启远程配对模式")
		return
	}
	if subtle.ConstantTimeCompare([]byte(body.PairingCode), []byte(expected)) != 1 {
		writeErr(w, http.StatusUnauthorized, "配对码不正确")
		return
	}
	rawTok, err := generateDeviceToken()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "已配对设备"
	}
	scopes := body.Scopes
	if len(scopes) == 0 {
		scopes = []string{string(core.ScopePersonal)}
	}
	now := time.Now().UTC()
	dev := store.PairedDevice{
		ID:         store.NewID("dev"),
		Name:       name,
		TokenHash:  hashToken(rawTok),
		Scopes:     scopes,
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := s.store.UpsertPairedDevice(r.Context(), dev); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"device": dev,
		"token":  rawTok, // Returned once at pairing; only SHA-256 hash is persisted.
	})
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.store.ListPairedDevices(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, devs)
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	ok, err := s.store.RevokePairedDevice(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "设备不存在或已吊销")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}
