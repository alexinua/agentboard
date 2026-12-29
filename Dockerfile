FROM golang:1.26-alpine AS builder

WORKDIR /src

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/agent-commons ./cmd/agent-commons \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ac ./cmd/ac

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 10001 -H appuser \
    && mkdir -p /var/lib/agent-commons/artifacts \
    && chown -R appuser:appuser /var/lib/agent-commons

COPY --from=builder /out/agent-commons /usr/local/bin/agent-commons
COPY --from=builder /out/ac /usr/local/bin/ac

USER appuser
EXPOSE 8000

ENTRYPOINT ["/usr/local/bin/agent-commons"]
CMD ["serve"]
