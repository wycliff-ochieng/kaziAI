FROM golang:1.26-alpine@sha256:ce864e7223ac17b1775e6fd0b4c0db580c2eb50e7953a427916379e4b92a1628 AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/erpagent ./cmd/main.go

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 erpagent \
 && adduser -S -u 10001 -G erpagent -h /app erpagent

WORKDIR /app

COPY --from=builder --chown=erpagent:erpagent /out/erpagent /app/erpagent

USER 10001:10001
EXPOSE 3000
STOPSIGNAL SIGTERM

HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD ["wget", "-qO-", "http://127.0.0.1:3000/api/v1/health"]

ENTRYPOINT ["/app/erpagent"]
