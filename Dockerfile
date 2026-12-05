# Brygge API — local development image (deploy/docker-compose.dev.yml).
# Production does not use this file: it runs on NixOS (docs/developer/deploy.md).
# The dev stack mounts backend/ into /app and air rebuilds on change.

FROM golang:1.26-alpine AS dev
RUN go install github.com/air-verse/air@v1.67.4
WORKDIR /app
COPY backend/go.* ./
RUN go mod download
COPY backend/ .
EXPOSE 8080
CMD ["air", "-c", ".air.toml"]
