# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183
FROM golang:1.27.5-alpine3.24@sha256:b06f2e2c1335c73a9a528db388690cf5190e2d93d1352bfe962ddd2cfc21b968 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/carma ./cmd/carma \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/carma-migrate ./cmd/carma-migrate \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/carma-reminders ./cmd/carma-reminders

FROM alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
WORKDIR /app
RUN apk add --no-cache ca-certificates wget \
 && addgroup -g 10001 -S carma \
 && adduser -u 10001 -S -G carma carma \
 && mkdir -p /data/assets \
 && chown -R carma:carma /app /data/assets
COPY --from=builder /out/carma /out/carma-migrate /out/carma-reminders ./
COPY --chown=carma:carma static ./static
ENV PORT=4700 ASSET_ROOT=/data/assets
USER carma
EXPOSE 4700
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD wget -q -O - http://127.0.0.1:4700/health || exit 1
CMD ["./carma"]
