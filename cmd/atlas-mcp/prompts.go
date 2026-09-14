package main

import (
	"encoding/json"
	"fmt"
)

type promptArg struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type promptDef struct {
	Name        string
	Description string
	Arguments   []promptArg
	Render      func(args map[string]string) (string, error)
}

func atlasPrompts() []promptDef {
	return []promptDef{
		{
			Name:        "delegate-least-privilege",
			Description: "Guide an agent to issue a narrow, short-lived capability for a specific task and revoke it once done.",
			Arguments: []promptArg{
				{Name: "principal", Description: "SPIFFE ID of the issuing workload", Required: true},
				{Name: "delegate", Description: "SPIFFE ID of the receiving agent", Required: true},
				{Name: "scope", Description: "Comma-separated least-privilege scopes", Required: true},
			},
			Render: func(args map[string]string) (string, error) {
				p, d, sc := args["principal"], args["delegate"], args["scope"]
				if p == "" || d == "" || sc == "" {
					return "", fmt.Errorf("principal, delegate, and scope arguments are required")
				}
				return fmt.Sprintf(
					"Issue a short-lived Atlas delegation using atlas_issue from %s to %s with scope [%s] and ttlSeconds=900. "+
						"Verify the returned record with atlas_verify before trusting it, and call atlas_revoke on its instance id as soon as the task finishes.",
					p, d, sc), nil
			},
		},
		{
			Name:        "audit-revocations",
			Description: "Inspect recent Atlas audit events and active delegations to check for stale or unrevoked capabilities.",
			Arguments:   []promptArg{},
			Render: func(_ map[string]string) (string, error) {
				return "Read atlas://delegations, atlas://audit, and atlas://stats (or call atlas_delegations and atlas_audit) to review active vs revoked delegations and verify snapshot freshness.", nil
			},
		},
	}
}

func (s *Server) promptList() []map[string]any {
	out := make([]map[string]any, 0, len(s.prompts))
	for _, p := range s.prompts {
		out = append(out, map[string]any{
			"name":        p.Name,
			"description": p.Description,
			"arguments":   p.Arguments,
		})
	}
	return out
}

func (s *Server) getPrompt(req *rpcRequest, reply func(any, *rpcError) (*rpcResponse, bool)) (*rpcResponse, bool) {
	var params struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
		return reply(nil, &rpcError{Code: -32602, Message: "invalid params: prompt name is required"})
	}
	for _, p := range s.prompts {
		if p.Name == params.Name {
			text, err := p.Render(params.Arguments)
			if err != nil {
				return reply(nil, &rpcError{Code: -32602, Message: err.Error()})
			}
			return reply(map[string]any{
				"description": p.Description,
				"messages": []map[string]any{{
					"role":    "user",
					"content": map[string]any{"type": "text", "text": text},
				}},
			}, nil)
		}
	}
	return reply(nil, &rpcError{Code: -32602, Message: "unknown prompt: " + params.Name})
}
