# syntax=docker/dockerfile:1

FROM golang:1.26-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0
ENV GOPROXY=https://goproxy.cn,https://proxy.golang.org,direct
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG BUILD_TIME=unknown
RUN go build -trimpath -ldflags "-s -w -X apphub/internal/version.Version=${VERSION} -X apphub/internal/version.BuildTime=${BUILD_TIME}" -o /out/apphub ./cmd/apphub

FROM alpine:latest
# adb is the only heavy runtime dependency; all Android parsing happens in Go.
RUN apk add --no-cache android-tools-adb ca-certificates tzdata
COPY --from=build /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=build /out/apphub /usr/local/bin/apphub
WORKDIR /app
RUN mkdir -p /app/data
EXPOSE 8026
ENTRYPOINT ["/usr/local/bin/apphub", "-config", "/app/config.yaml"]
