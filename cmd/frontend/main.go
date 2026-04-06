package main

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
)

//go:embed dist
var static embed.FS

func main() {
	port     := envOr("PORT", "8080")
	k8sURL   := envOr("K8S_MCP_URL", "http://localhost:8081")
	awsURL   := envOr("AWS_MCP_URL", "http://localhost:8082")
	modelID  := envOr("BEDROCK_MODEL_ID", "anthropic.claude-3-5-sonnet-20241022-v2:0")
	region   := envOr("AWS_REGION", "us-east-1")

	cfg, err := config.LoadDefaultConfig(context.Background(), config.WithRegion(region))
	if err != nil {
		slog.Error("aws config", "err", err)
		os.Exit(1)
	}
	bdr := bedrockruntime.NewFromConfig(cfg)

	dist, err := fs.Sub(static, "dist")
	if err != nil {
		slog.Error("embed sub", "err", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })

	// Agent — Bedrock + MCP tool calling
	mux.HandleFunc("POST /api/chat", chatHandler(bdr, modelID, k8sURL, awsURL))

	// Proxy backend calls so the browser only talks to one origin
	mux.Handle("/k8s/", proxy(k8sURL, "/k8s"))
	mux.Handle("/aws/", proxy(awsURL, "/aws"))

	// SPA: serve static assets, fall back to index.html for client-side routes
	mux.Handle("/", spaHandler(http.FileServer(http.FS(dist))))

	slog.Info("frontend listening", "port", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}
}

// proxy strips prefix and forwards to target.
func proxy(target, prefix string) http.Handler {
	u, _ := url.Parse(target)
	rp := httputil.NewSingleHostReverseProxy(u)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
		rp.ServeHTTP(w, r)
	})
}

// spaHandler returns index.html for any path that doesn't match a real file.
func spaHandler(fs http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Let the file server try; if it 404s, serve index.html instead
		rec := &responseRecorder{ResponseWriter: w, code: 200}
		fs.ServeHTTP(rec, r)
		if rec.code == 404 {
			r.URL.Path = "/"
			fs.ServeHTTP(w, r)
		}
	})
}

type responseRecorder struct {
	http.ResponseWriter
	code    int
	written bool
}

func (r *responseRecorder) WriteHeader(code int) {
	r.code = code
	if code != 404 {
		r.ResponseWriter.WriteHeader(code)
		r.written = true
	}
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	if r.code == 404 {
		return len(b), nil // discard 404 body
	}
	return r.ResponseWriter.Write(b)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
