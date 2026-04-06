# MCP Dashboard

A minimal infrastructure dashboard with two MCP servers (Kubernetes, AWS S3) and a React frontend, all running as scratch Docker images.

```
cmd/
  k8s-mcp/    — MCP server: Kubernetes deployments
  aws-mcp/    — MCP server: AWS S3 buckets & objects
  frontend/   — Go binary that embeds and serves the React app
frontend/     — Vite + React + TypeScript source
```

---

## Services

| Service | Default port | What it exposes |
|---|---|---|
| frontend | 8080 | React SPA + reverse proxy to backends |
| k8s-mcp | 8081 | `POST /mcp`, `GET /api/deployments`, `GET /healthz` |
| aws-mcp | 8082 | `POST /mcp`, `GET /api/buckets`, `GET /api/objects`, `GET /healthz` |

The frontend proxies `/k8s/*` → k8s-mcp and `/aws/*` → aws-mcp, so the MCP servers are never exposed directly to the browser in production.

---

## MCP Tools

### k8s-mcp

| Tool | Arguments | Returns |
|---|---|---|
| `list_deployments` | `namespace` (optional) | All deployments: name, namespace, desired/ready/available replicas |
| `get_deployment` | `name`, `namespace` | Single deployment detail |

### aws-mcp

| Tool | Arguments | Returns |
|---|---|---|
| `list_buckets` | — | All S3 buckets: name, creation date |
| `list_objects` | `bucket`, `prefix` (optional) | Objects: key, size, last modified, storage class |

All tools are called via JSON-RPC 2.0:

```bash
curl -s -X POST http://localhost:8081/mcp \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_deployments","arguments":{}}}'
```

---

## Local Development

### Prerequisites

- Go 1.23+
- Node 22+
- A kubeconfig (`~/.kube/config`) pointing at a cluster
- AWS credentials (`~/.aws/credentials` or env vars)

### Run

```bash
# 1. Install Go dependencies
go mod tidy

# 2. Install frontend dependencies
cd frontend && npm install && cd ..

# 3. Start each service in a separate terminal
go run ./cmd/k8s-mcp          # :8081
go run ./cmd/aws-mcp          # :8082
cd frontend && npm run dev    # :5173 (with proxy to 8081/8082)
```

Open `http://localhost:5173`.

### Configuration

All config is via environment variables. Copy `.env.example` to `.env` for reference.

| Variable | Default | Description |
|---|---|---|
| `PORT` | per service | Listening port |
| `KUBECONFIG` | `~/.kube/config` | Path to kubeconfig (k8s-mcp, local dev only) |
| `AWS_REGION` | `us-east-1` | AWS region (aws-mcp) |
| `AWS_ACCESS_KEY_ID` | — | AWS key (local dev; IRSA takes over in EKS) |
| `AWS_SECRET_ACCESS_KEY` | — | AWS secret |
| `K8S_MCP_URL` | `http://localhost:8081` | Backend URL for frontend proxy |
| `AWS_MCP_URL` | `http://localhost:8082` | Backend URL for frontend proxy |

---

## Docker

### Build images individually

```bash
# From repo root (all Dockerfiles use . as context)
docker build -f cmd/k8s-mcp/Dockerfile  -t k8s-mcp  .
docker build -f cmd/aws-mcp/Dockerfile  -t aws-mcp  .
docker build -f cmd/frontend/Dockerfile -t frontend .
```

The frontend Dockerfile is a 3-stage build: Node (Vite build) → Go (embed assets + compile) → scratch. Final images are ~10–15 MB.

### Run with Docker Compose

```bash
cp .env.example .env        # fill in AWS creds for local dev
docker compose up --build
```

Open `http://localhost:8080`.

To stop: `docker compose down`

---

## Credentials in Different Environments

### Local (docker compose)

The compose file mounts `~/.kube` and `~/.aws` as read-only volumes into the containers. Set `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` in `.env` if you don't use profiles.

### EKS

- **k8s-mcp** uses `rest.InClusterConfig()` automatically — bind its ServiceAccount to a ClusterRole with read access to `deployments`.
- **aws-mcp** uses IRSA — annotate its ServiceAccount with an IAM role ARN that has `s3:ListAllMyBuckets` and `s3:ListBucket`.
- Drop the volume mounts from the Deployment manifests.

---

## Docker Images

All images land on `scratch` — no shell, no package manager, no OS.

| Layer | Contents |
|---|---|
| `/etc/ssl/certs/ca-certificates.crt` | TLS root certs (for AWS/k8s API calls) |
| `/etc/passwd` | Minimal passwd file (for `USER nobody`) |
| `/binary` | Single statically linked Go binary |

Security context for all pods in EKS:

```yaml
securityContext:
  runAsNonRoot: true
  readOnlyRootFilesystem: true
  allowPrivilegeEscalation: false
  capabilities:
    drop: ["ALL"]
```
