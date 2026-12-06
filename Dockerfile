# Brygge API — local development image (deploy/docker-compose.dev.yml).
# Production does not use this file: it runs on NixOS (docs/developer/deploy.md).
# The dev stack mounts backend/ into /app and air rebuilds on change.

FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS dev
RUN go install github.com/air-verse/air@v1.67.4
# The faktura PDF renderer (BRY-739): typst and Inter from Alpine. DejaVu Sans
# Mono is built into typst. Production pins both through Nix instead.
RUN apk add --no-cache typst font-inter
ENV BRYGGE_TYPST=/usr/bin/typst BRYGGE_FAKTURA_FONTS=/usr/share/fonts/inter
WORKDIR /app
COPY backend/go.* ./
RUN go mod download
COPY backend/ .
EXPOSE 8080
CMD ["air", "-c", ".air.toml"]
