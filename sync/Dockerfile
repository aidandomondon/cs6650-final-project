# Relay image. Build from the sync/ folder:
#   docker build -t relay sync

# ---- Build stage: compile a static binary ----
FROM golang:1.27 AS build
WORKDIR /src

# Copy the module files first so this layer is cached until dependencies change.
COPY go.mod go.sum ./
RUN go mod download

# The relay is several packages (protocol, store, relay, cmd/relay), so copy them all.
COPY . .
# CGO off gives a static binary that runs on a minimal image; -s -w strips debug info.
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /relay ./cmd/relay

# ---- Run stage: small image with just the binary ----
FROM alpine:3
# Don't run the server as root.
RUN adduser -D -u 10001 app
USER app
COPY --from=build /relay /relay

# The relay listens on :8080 (see cmd/relay/main.go).
EXPOSE 8080
ENTRYPOINT ["/relay"]
