package main

import (
	"context"
	"encoding/json"
	"time"
)

type resourceDef struct {
	URI         string
	Name        string
	Description string
	MimeType    string
	Fetch       func(ctx context.Context, c *Client) (json.RawMessage, error)
}

func atlasResources() []resourceDef {
	return []resourceDef{
		{
			URI:         "atlas://graph",
			Name:        "Delegation Graph",
			Description: "Current principal → delegate trust graph with scopes and revocation status.",
			MimeType:    "application/json",
			Fetch:       func(ctx context.Context, c *Client) (json.RawMessage, error) { return c.Graph(ctx) },
		},
		{
			URI:         "atlas://delegations",
			Name:        "Issued Delegations",
			Description: "All delegations recorded by this Atlas Server session.",
			MimeType:    "application/json",
			Fetch:       func(ctx context.Context, c *Client) (json.RawMessage, error) { return c.Delegations(ctx) },
		},
		{
			URI:         "atlas://audit",
			Name:        "Audit Log",
			Description: "Most recent 50 issue, verify, and revoke events.",
			MimeType:    "application/json",
			Fetch:       func(ctx context.Context, c *Client) (json.RawMessage, error) { return c.Audit(ctx, 50) },
		},
		{
			URI:         "atlas://stats",
			Name:        "Server Counters",
			Description: "Issued, verified, revoked, and snapshot-age metrics.",
			MimeType:    "application/json",
			Fetch:       func(ctx context.Context, c *Client) (json.RawMessage, error) { return c.Stats(ctx) },
		},
		{
			URI:         "atlas://bundle",
			Name:        "Trust Bundle",
			Description: "Relying-party trust bundle (public keys + signed revocation snapshot).",
			MimeType:    "application/json",
			Fetch:       func(ctx context.Context, c *Client) (json.RawMessage, error) { return c.Bundle(ctx) },
		},
	}
}

func (s *Server) resourceList() []map[string]any {
	out := make([]map[string]any, 0, len(s.resources))
	for _, r := range s.resources {
		out = append(out, map[string]any{
			"uri":         r.URI,
			"name":        r.Name,
			"description": r.Description,
			"mimeType":    r.MimeType,
		})
	}
	return out
}

func (s *Server) readResource(req *rpcRequest, reply func(any, *rpcError) (*rpcResponse, bool)) (*rpcResponse, bool) {
	var params struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.URI == "" {
		return reply(nil, &rpcError{Code: -32602, Message: "invalid params: resource uri is required"})
	}
	for _, r := range s.resources {
		if r.URI == params.URI {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			raw, err := r.Fetch(ctx, s.client)
			if err != nil {
				return reply(nil, &rpcError{Code: -32603, Message: err.Error()})
			}
			return reply(map[string]any{
				"contents": []map[string]any{{
					"uri":      r.URI,
					"mimeType": r.MimeType,
					"text":     pretty(raw),
				}},
			}, nil)
		}
	}
	return reply(nil, &rpcError{Code: -32602, Message: "unknown resource: " + params.URI})
}
