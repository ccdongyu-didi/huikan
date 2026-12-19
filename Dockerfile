FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go ./
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/huikan .

FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 huikan \
    && adduser -D -H -u 10001 -G huikan huikan \
    && mkdir -p /app/data \
    && chown huikan:huikan /app/data
WORKDIR /app
COPY --from=build /out/huikan /usr/local/bin/huikan
USER huikan
ENV LISTEN_ADDR=0.0.0.0:8080 DB_PATH=/app/data/trades.db TZ=Asia/Shanghai
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/api/health || exit 1
ENTRYPOINT ["/usr/local/bin/huikan"]
