# ── stage 1: build UI ─────────────────────────────────────────────────────────
FROM node:22-alpine AS ui-builder

WORKDIR /ui
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci --ignore-scripts

COPY frontend/ ./
RUN npm run build          # outputs to /ui/dist

# ── stage 2: embed UI + build Go server ───────────────────────────────────────
FROM golang:1.23-alpine AS go-builder

RUN apk add --no-cache ca-certificates

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=ui-builder /ui/dist ./cmd/frontend/dist

RUN CGO_ENABLED=0 GOOS=linux go build \
      -trimpath \
      -ldflags="-s -w" \
      -o /bin/frontend \
      ./cmd/frontend

# ── stage 3: runtime ──────────────────────────────────────────────────────────
FROM scratch

COPY --from=go-builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=go-builder /etc/passwd /etc/passwd
COPY --from=go-builder /bin/frontend /frontend

USER nobody

EXPOSE ${PORT:-8080}

ENTRYPOINT ["/frontend"]
