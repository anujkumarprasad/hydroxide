# Multi-stage Dockerfile for Hydroxide
# Produces a minimal, low-resource container image (~15MB RAM runtime)

FROM golang:1.26.11-alpine AS builder

RUN apk add --no-cache ca-certificates git

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /bin/hydroxide ./cmd/hydroxide

# Runtime image
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget

COPY --from=builder /bin/hydroxide /usr/local/bin/hydroxide

# Expose SMTP, IMAP, CardDAV, and Healthcheck
EXPOSE 1025 1143 8080 8081

# Data directory where bbolt databases and encrypted auth cache reside
VOLUME ["/root/.config/hydroxide"]

ENTRYPOINT ["hydroxide"]
CMD ["-smtp-host", "0.0.0.0", "-imap-host", "0.0.0.0", "-carddav-host", "0.0.0.0", "-health-host", "0.0.0.0", "-health-port", "8081", "serve"]
