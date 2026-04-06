package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go/document"
)

// ── Chat types (used by HTTP handler and frontend) ────────────────────────────

type ChatMsg struct {
	Role    string `json:"role"`    // "user" | "assistant"
	Content string `json:"content"`
}

type ChatReq struct {
	Message string    `json:"message"`
	History []ChatMsg `json:"history"`
}

type ChatResp struct {
	Reply string `json:"reply"`
}

// ── Bedrock tool definitions (mirror the MCP tools) ───────────────────────────

var bedrockTools = []types.Tool{
	toolSpec("list_deployments", "List Kubernetes deployments in a namespace.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"namespace": map[string]any{"type": "string", "description": "Namespace (omit for all)"},
		},
	}),
	toolSpec("get_deployment", "Get details of a specific Kubernetes deployment.", map[string]any{
		"type":     "object",
		"required": []string{"name", "namespace"},
		"properties": map[string]any{
			"name":      map[string]any{"type": "string"},
			"namespace": map[string]any{"type": "string"},
		},
	}),
	toolSpec("list_buckets", "List all AWS S3 buckets.", map[string]any{
		"type": "object", "properties": map[string]any{},
	}),
	toolSpec("list_objects", "List objects inside an S3 bucket.", map[string]any{
		"type":     "object",
		"required": []string{"bucket"},
		"properties": map[string]any{
			"bucket": map[string]any{"type": "string"},
			"prefix": map[string]any{"type": "string", "description": "Key prefix filter"},
		},
	}),
}

func toolSpec(name, desc string, schema map[string]any) types.Tool {
	return &types.ToolMemberToolSpec{
		Value: types.ToolSpecification{
			Name:        aws.String(name),
			Description: aws.String(desc),
			InputSchema: &types.ToolInputSchemaMemberJson{
				Value: document.NewLazyDocument(schema),
			},
		},
	}
}

// ── HTTP handler ──────────────────────────────────────────────────────────────

func chatHandler(bdr *bedrockruntime.Client, modelID, k8sURL, awsURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req ChatReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", 400)
			return
		}

		// Build Bedrock message list from history + new message
		msgs := make([]types.Message, 0, len(req.History)+1)
		for _, m := range req.History {
			role := types.ConversationRoleUser
			if m.Role == "assistant" {
				role = types.ConversationRoleAssistant
			}
			msgs = append(msgs, types.Message{
				Role:    role,
				Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: m.Content}},
			})
		}
		msgs = append(msgs, types.Message{
			Role:    types.ConversationRoleUser,
			Content: []types.ContentBlock{&types.ContentBlockMemberText{Value: req.Message}},
		})

		reply, err := agentLoop(r.Context(), bdr, modelID, msgs, k8sURL, awsURL)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(ChatResp{Reply: reply})
	}
}

// ── Agentic loop: Converse → tool calls → Converse → … → text ────────────────

func agentLoop(ctx context.Context, bdr *bedrockruntime.Client, modelID string, msgs []types.Message, k8sURL, awsURL string) (string, error) {
	for {
		out, err := bdr.Converse(ctx, &bedrockruntime.ConverseInput{
			ModelId:  aws.String(modelID),
			Messages: msgs,
			ToolConfig: &types.ToolConfiguration{
				Tools: bedrockTools,
			},
		})
		if err != nil {
			return "", fmt.Errorf("bedrock converse: %w", err)
		}

		asst, ok := out.Output.(*types.ConverseOutputMemberMessage)
		if !ok {
			return "", fmt.Errorf("unexpected output type from Bedrock")
		}

		// If no tool use, return the text reply
		if out.StopReason != types.StopReasonToolUse {
			for _, block := range asst.Value.Content {
				if t, ok := block.(*types.ContentBlockMemberText); ok {
					return t.Value, nil
				}
			}
			return "", nil
		}

		// Append the assistant turn (contains tool use blocks)
		msgs = append(msgs, types.Message{
			Role:    types.ConversationRoleAssistant,
			Content: asst.Value.Content,
		})

		// Run each tool and collect results
		var results []types.ContentBlock
		for _, block := range asst.Value.Content {
			tu, ok := block.(*types.ContentBlockMemberToolUse)
			if !ok {
				continue
			}
			name := aws.ToString(tu.Value.Name)
			id := aws.ToString(tu.Value.ToolUseId)

			// Unmarshal document input → map
			raw, _ := json.Marshal(tu.Value.Input)
			var args map[string]any
			json.Unmarshal(raw, &args) //nolint:errcheck

			result, callErr := callMCPTool(ctx, name, args, k8sURL, awsURL)
			if callErr != nil {
				result = fmt.Sprintf("error: %s", callErr)
			}

			results = append(results, &types.ContentBlockMemberToolResult{
				Value: types.ToolResultBlock{
					ToolUseId: aws.String(id),
					Content: []types.ToolResultContentBlock{
						&types.ToolResultContentBlockMemberText{Value: result},
					},
				},
			})
		}

		// Append tool results as a user turn and loop
		msgs = append(msgs, types.Message{
			Role:    types.ConversationRoleUser,
			Content: results,
		})
	}
}

// ── MCP tool caller ───────────────────────────────────────────────────────────

func callMCPTool(ctx context.Context, name string, args map[string]any, k8sURL, awsURL string) (string, error) {
	var endpoint string
	switch name {
	case "list_deployments", "get_deployment":
		endpoint = k8sURL + "/mcp"
	case "list_buckets", "list_objects":
		endpoint = awsURL + "/mcp"
	default:
		return "", fmt.Errorf("unknown tool: %s", name)
	}

	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})

	req, _ := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var rpc struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct{ Message string `json:"message"` } `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpc); err != nil {
		return "", err
	}
	if rpc.Error != nil {
		return "", fmt.Errorf(rpc.Error.Message)
	}
	if len(rpc.Result.Content) > 0 {
		return rpc.Result.Content[0].Text, nil
	}
	return "", nil
}
