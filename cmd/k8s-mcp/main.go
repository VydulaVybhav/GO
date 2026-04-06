package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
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

type Deployment struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Desired   int32  `json:"desired"`
	Ready     int32  `json:"ready"`
	Available int32  `json:"available"`
}

// ── MCP tool definitions ──────────────────────────────────────────────────────

var tools = []map[string]any{
	{
		"name":        "list_deployments",
		"description": "List Kubernetes deployments in a namespace",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"namespace": map[string]any{
					"type":        "string",
					"description": "Namespace (omit for all namespaces)",
				},
			},
		},
	},
	{
		"name":        "get_deployment",
		"description": "Get a specific Kubernetes deployment",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"name", "namespace"},
			"properties": map[string]any{
				"name":      map[string]any{"type": "string"},
				"namespace": map[string]any{"type": "string"},
			},
		},
	},
}

// ── Main ──────────────────────────────────────────────────────────────────────

func main() {
	port := envOr("PORT", "8081")

	cfg, err := rest.InClusterConfig()
	if err != nil {
		kubeconfig := envOr("KUBECONFIG", clientcmd.RecommendedHomeFile)
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			slog.Error("kubeconfig", "err", err)
			os.Exit(1)
		}
	}

	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		slog.Error("k8s client", "err", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET /api/deployments", withCORS(restDeployments(cs)))
	mux.HandleFunc("POST /mcp", withCORS(mcpHandler(cs)))
	mux.HandleFunc("OPTIONS /mcp", withCORS(func(w http.ResponseWriter, _ *http.Request) {}))

	slog.Info("k8s-mcp listening", "port", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}
}

// ── Handlers ──────────────────────────────────────────────────────────────────

func restDeployments(cs *kubernetes.Clientset) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		deps, err := listDeployments(r.Context(), cs, r.URL.Query().Get("namespace"))
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(deps)
	}
}

func mcpHandler(cs *kubernetes.Clientset) http.HandlerFunc {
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
				"serverInfo":      map[string]any{"name": "k8s-mcp", "version": "0.1.0"},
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
			callTool(w, r.Context(), req.ID, p.Name, p.Arguments, cs)
		default:
			writeErr(w, req.ID, -32601, "method not found")
		}
	}
}

func callTool(w http.ResponseWriter, ctx context.Context, id json.RawMessage, name string, args map[string]any, cs *kubernetes.Clientset) {
	switch name {
	case "list_deployments":
		ns, _ := args["namespace"].(string)
		deps, err := listDeployments(ctx, cs, ns)
		if err != nil {
			writeErr(w, id, -32000, err.Error())
			return
		}
		writeOK(w, id, textContent(deps))

	case "get_deployment":
		n, _ := args["name"].(string)
		ns, _ := args["namespace"].(string)
		d, err := cs.AppsV1().Deployments(ns).Get(ctx, n, metav1.GetOptions{})
		if err != nil {
			writeErr(w, id, -32000, err.Error())
			return
		}
		var desired int32
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		writeOK(w, id, textContent(Deployment{
			Name:      d.Name,
			Namespace: d.Namespace,
			Desired:   desired,
			Ready:     d.Status.ReadyReplicas,
			Available: d.Status.AvailableReplicas,
		}))

	default:
		writeErr(w, id, -32601, fmt.Sprintf("unknown tool: %s", name))
	}
}

// ── Kubernetes helpers ────────────────────────────────────────────────────────

func listDeployments(ctx context.Context, cs *kubernetes.Clientset, namespace string) ([]Deployment, error) {
	if namespace == "" {
		namespace = metav1.NamespaceAll
	}
	list, err := cs.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]Deployment, 0, len(list.Items))
	for _, d := range list.Items {
		var desired int32
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		out = append(out, Deployment{
			Name:      d.Name,
			Namespace: d.Namespace,
			Desired:   desired,
			Ready:     d.Status.ReadyReplicas,
			Available: d.Status.AvailableReplicas,
		})
	}
	return out, nil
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
