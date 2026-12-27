package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
)

const modernProtocol = "2026-07-28"

var (
	legacyProtocols = []string{"2025-11-25", "2025-06-18", "2025-03-26"}
	clientInfo      = map[string]string{"name": "Linyan", "version": "0.6"}
)

type wireProtocol struct {
	version       string
	sessionID     string
	serverVersion string
}

// Negotiate with metadata and discovery before sending any operation. Only this phase
// may choose another protocol. Concurrent calls share the handshake and can cancel their wait.
func (c *Client) negotiate(ctx context.Context) (wireProtocol, error) {
	for {
		if err := ctx.Err(); err != nil {
			return wireProtocol{}, classifyContextErr(err)
		}
		c.protocolMu.Lock()
		if c.protocol.version != "" {
			protocol := c.protocol
			c.protocolMu.Unlock()
			return protocol, nil
		}
		if pending := c.negotiating; pending != nil {
			c.protocolMu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return wireProtocol{}, classifyContextErr(ctx.Err())
			case <-c.baseCtx.Done():
				return wireProtocol{}, ErrClientClosed
			}
		}
		c.negotiating = make(chan struct{})
		c.protocolMu.Unlock()

		negotiationCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
		stop := context.AfterFunc(c.baseCtx, cancel)
		protocol, err := c.discoverProtocol(negotiationCtx)
		stop()
		cancel()

		c.protocolMu.Lock()
		if err == nil {
			c.protocol = protocol
		}
		close(c.negotiating)
		c.negotiating = nil
		c.protocolMu.Unlock()
		return protocol, err
	}
}

func (c *Client) invalidateProtocol(expired wireProtocol) {
	c.protocolMu.Lock()
	defer c.protocolMu.Unlock()
	if c.protocol == expired {
		c.protocol = wireProtocol{}
	}
}

func (c *Client) discoverProtocol(ctx context.Context) (wireProtocol, error) {
	protocol := wireProtocol{version: modernProtocol}
	resp, _, err := c.doHTTP(ctx, protocol, "server/discover", map[string]any{}, nil, false)
	legacyVersion := legacyProtocols[0]
	switch {
	case resp.Error != nil && resp.Error.Code == -32022:
		var data struct {
			Supported []string `json:"supported"`
		}
		raw, _ := json.Marshal(resp.Error.Data)
		_ = json.Unmarshal(raw, &data)
		legacyVersion = matchingLegacyVersion(data.Supported)
		if legacyVersion == "" || slices.Contains(data.Supported, modernProtocol) {
			return wireProtocol{}, fmt.Errorf("%w: no mutually supported MCP protocol version", ErrProtocol)
		}
	case resp.Error != nil && resp.Error.Code == -32601:
		// Legacy JSON-RPC services may respond with Method not found.
	case legacyDiscoveryRejection(resp, err):
		// Legacy Streamable HTTP services may require initialize before any discovery.
	case err != nil:
		return wireProtocol{}, err
	case resp.Error != nil:
		return wireProtocol{}, fmt.Errorf("%w: %v", ErrProtocol, resp.Error)
	default:
		var result struct {
			ResultType string   `json:"resultType"`
			Supported  []string `json:"supportedVersions"`
			Meta       struct {
				Server implementationInfo `json:"io.modelcontextprotocol/serverInfo"`
			} `json:"_meta"`
		}
		if err := json.Unmarshal(resp.Result, &result); err != nil || result.ResultType != "complete" || !slices.Contains(result.Supported, modernProtocol) {
			return wireProtocol{}, fmt.Errorf("%w: invalid stateless discovery result", ErrProtocol)
		}
		protocol.serverVersion = result.Meta.Server.Name + "/" + result.Meta.Server.Version
		return protocol, nil
	}
	return c.initializeLegacy(ctx, legacyVersion)
}

func matchingLegacyVersion(supported []string) string {
	for _, version := range legacyProtocols {
		if slices.Contains(supported, version) {
			return version
		}
	}
	return ""
}

func legacyDiscoveryRejection(resp jsonRPCResponse, err error) bool {
	var ce *ClientError
	// Recognized modern errors fail closed, including header mismatch and missing capabilities.
	if resp.Error != nil && resp.Error.Code <= -32020 && resp.Error.Code >= -32099 {
		return false
	}
	return errors.As(err, &ce) && (ce.Status == http.StatusBadRequest || ce.Status == http.StatusMethodNotAllowed)
}

type implementationInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (c *Client) initializeLegacy(ctx context.Context, preferred string) (wireProtocol, error) {
	resp, _, err := c.doHTTP(ctx, wireProtocol{}, "initialize", map[string]any{
		"protocolVersion": preferred,
		"capabilities":    map[string]any{},
		"clientInfo":      clientInfo,
	}, nil, false)
	if err != nil {
		return wireProtocol{}, err
	}
	if resp.Error != nil {
		return wireProtocol{}, fmt.Errorf("%w: legacy initialize: %v", ErrProtocol, resp.Error)
	}
	var result struct {
		Version string             `json:"protocolVersion"`
		Server  implementationInfo `json:"serverInfo"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil || !slices.Contains(legacyProtocols, result.Version) {
		return wireProtocol{}, fmt.Errorf("%w: unsupported legacy initialization result", ErrProtocol)
	}
	for _, c := range resp.sessionID {
		if c < 0x21 || c > 0x7E {
			return wireProtocol{}, fmt.Errorf("%w: invalid legacy session ID", ErrProtocol)
		}
	}
	protocol := wireProtocol{version: result.Version, sessionID: resp.sessionID, serverVersion: result.Server.Name + "/" + result.Server.Version}
	_, _, err = c.doHTTP(ctx, protocol, "notifications/initialized", nil, nil, true)
	return protocol, err
}

func completeResult(protocol wireProtocol, resultType string) bool {
	return resultType == "complete" || (resultType == "" && protocol.version != modernProtocol)
}
