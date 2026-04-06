package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ── MCP JSON-RPC types ────────────────────────────────────────────────────────

type mcpReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpErr         `json:"error,omitempty"`
}

type mcpErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ── Domain types ──────────────────────────────────────────────────────────────

type Bucket struct {
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
	StorageClass string    `json:"storage_class"`
}

// ── MCP tool definitions ──────────────────────────────────────────────────────

var tools = []map[string]any{
	{
		"name":        "list_buckets",
		"description": "List all S3 buckets",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		"name":        "list_objects",
		"description": "List objects in an S3 bucket",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"bucket"},
			"properties": map[string]any{
				"bucket": map[string]any{"type": "string"},
				"prefix": map[string]any{"type": "string", "description": "Key prefix filter"},
			},
		},
	},
}

// ── Main ──────────────────────────────────────────────────────────────────────

func main() {
	port := envOr("PORT", "8082")
	region := envOr("AWS_REGION", "us-east-1")

	cfg, err := config.LoadDefaultConfig(context.Background(), config.WithRegion(region))
	if err != nil {
		slog.Error("aws config", "err", err)
		os.Exit(1)
	}
	s3c := s3.NewFromConfig(cfg)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET /api/buckets", withCORS(restBuckets(s3c)))
	mux.HandleFunc("GET /api/objects", withCORS(restObjects(s3c)))
	mux.HandleFunc("POST /mcp", withCORS(mcpHandler(s3c)))
	mux.HandleFunc("OPTIONS /mcp", withCORS(func(w http.ResponseWriter, _ *http.Request) {}))

	slog.Info("aws-mcp listening", "port", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}
}

// ── Handlers ──────────────────────────────────────────────────────────────────

func restBuckets(s3c *s3.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		buckets, err := listBuckets(r.Context(), s3c)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(buckets)
	}
}

func restObjects(s3c *s3.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bucket := r.URL.Query().Get("bucket")
		prefix := r.URL.Query().Get("prefix")
		if bucket == "" {
			http.Error(w, "bucket required", 400)
			return
		}
		objects, err := listObjects(r.Context(), s3c, bucket, prefix)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(objects)
	}
}

func mcpHandler(s3c *s3.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req mcpReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, nil, -32700, "parse error")
			return
		}
		w.Header().Set("Content-Type", "application/json")

		switch req.Method {
		case "initialize":
			writeOK(w, req.ID, map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "aws-mcp", "version": "0.1.0"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tools/list":
			writeOK(w, req.ID, map[string]any{"tools": tools})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				writeErr(w, req.ID, -32602, "invalid params")
				return
			}
			callTool(w, r.Context(), req.ID, p.Name, p.Arguments, s3c)
		default:
			writeErr(w, req.ID, -32601, "method not found")
		}
	}
}

func callTool(w http.ResponseWriter, ctx context.Context, id json.RawMessage, name string, args map[string]any, s3c *s3.Client) {
	switch name {
	case "list_buckets":
		buckets, err := listBuckets(ctx, s3c)
		if err != nil {
			writeErr(w, id, -32000, err.Error())
			return
		}
		writeOK(w, id, textContent(buckets))

	case "list_objects":
		bucket, _ := args["bucket"].(string)
		prefix, _ := args["prefix"].(string)
		objects, err := listObjects(ctx, s3c, bucket, prefix)
		if err != nil {
			writeErr(w, id, -32000, err.Error())
			return
		}
		writeOK(w, id, textContent(objects))

	default:
		writeErr(w, id, -32601, fmt.Sprintf("unknown tool: %s", name))
	}
}

// ── AWS helpers ───────────────────────────────────────────────────────────────

func listBuckets(ctx context.Context, s3c *s3.Client) ([]Bucket, error) {
	out, err := s3c.ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		return nil, err
	}
	result := make([]Bucket, 0, len(out.Buckets))
	for _, b := range out.Buckets {
		result = append(result, Bucket{
			Name:    aws.ToString(b.Name),
			Created: aws.ToTime(b.CreationDate),
		})
	}
	return result, nil
}

func listObjects(ctx context.Context, s3c *s3.Client, bucket, prefix string) ([]Object, error) {
	out, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	})
	if err != nil {
		return nil, err
	}
	result := make([]Object, 0, len(out.Contents))
	for _, o := range out.Contents {
		result = append(result, Object{
			Key:          aws.ToString(o.Key),
			Size:         aws.ToInt64(o.Size),
			LastModified: aws.ToTime(o.LastModified),
			StorageClass: string(o.StorageClass),
		})
	}
	return result, nil
}

// ── Utility ───────────────────────────────────────────────────────────────────

func textContent(v any) map[string]any {
	b, _ := json.MarshalIndent(v, "", "  ")
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}}
}

func writeOK(w http.ResponseWriter, id json.RawMessage, result any) {
	json.NewEncoder(w).Encode(mcpResp{JSONRPC: "2.0", ID: id, Result: result})
}

func writeErr(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	json.NewEncoder(w).Encode(mcpResp{JSONRPC: "2.0", ID: id, Error: &mcpErr{Code: code, Message: msg}})
}

func withCORS(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		h(w, r)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
