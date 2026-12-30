# One static, CGO-free binary on a distroless base (no shell, runs as nonroot).
# The dashboard is built first and embedded at / (web/webui.go); the API
# under /v1 and the probes are served by the same binary.
FROM node:24-alpine AS web
WORKDIR /web
RUN corepack enable && corepack prepare pnpm@12.26.0 --activate
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web ./
RUN pnpm build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY CHANGELOG.md changelog.go ./
COPY api api
COPY cmd cmd
COPY internal internal
COPY migrations migrations
COPY web/webui.go ./web/webui.go
COPY --from=web /web/dist ./web/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/herald ./cmd/herald

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/herald /herald
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/herald", "healthcheck"]
ENTRYPOINT ["/herald"]
CMD ["serve"]
