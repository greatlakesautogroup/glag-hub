FROM node:24-alpine AS catalog
WORKDIR /build
COPY api/actions.json api/schema.sql ./api/
COPY tools/ ./tools/
RUN mkdir -p web/src/api && node tools/generate-actions.mjs && node --test tools/generate-actions.test.mjs

FROM node:24-alpine AS web-build
WORKDIR /build
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/src/ ./src/
COPY web/tests/ ./tests/
COPY web/public/ ./public/
COPY --from=catalog /build/web/src/api/actions.ts ./src/api/
RUN npm test && npm run build

FROM golang:1.27-alpine AS api-build
WORKDIR /build
ENV CGO_ENABLED=0 GOFLAGS=-trimpath
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
COPY --from=catalog /build/api/actions.go /build/api/schema.sql ./
RUN --mount=type=cache,target=/root/.cache/go-build go test ./... && go build -o /hub .

FROM alpine:3.23 AS hub
WORKDIR /app
COPY --from=api-build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=api-build /hub /app/hub
COPY --from=web-build /build/dist/ ./public/
USER 65532:65532
EXPOSE 8080
CMD ["/app/hub"]
