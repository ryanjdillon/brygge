# Brygge API — local development image (deploy/docker-compose.dev.yml).
# Production does not use this file: it runs on NixOS (docs/developer/deploy.md).
# The dev stack mounts backend/ into /app and air rebuilds on change.

FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS dev
ARG TARGETARCH
RUN go install github.com/air-verse/air@v1.67.4
# The faktura PDF renderer (BRY-739), pinned to what production gets from Nix
# so dev renders the same: typst 0.15.1 (static musl release build,
# https://github.com/typst/typst/releases/tag/v0.15.1) and the Inter 4.1
# weights faktura.typ uses (https://github.com/rsms/inter/releases/tag/v4.1).
# DejaVu Sans Mono is built into typst. Each download is checked by sha256.
RUN set -eu; \
    apk add --no-cache xz; \
    case "$TARGETARCH" in \
      amd64) arch=x86_64; sum=a6d077d0a95eed5a2eba715b2dae06be954f624ccbf85758a03f389ded33118c ;; \
      arm64) arch=aarch64; sum=5aa8d74a3d906e60ea12a66ac2f37f8eef1b14cbad7182a745e393a10c23dcee ;; \
      *) echo "unsupported arch $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    cd /tmp; \
    wget -q "https://github.com/typst/typst/releases/download/v0.15.1/typst-$arch-unknown-linux-musl.tar.xz"; \
    echo "$sum  typst-$arch-unknown-linux-musl.tar.xz" | sha256sum -c -; \
    tar -xJf "typst-$arch-unknown-linux-musl.tar.xz"; \
    install -m 0755 "typst-$arch-unknown-linux-musl/typst" /usr/local/bin/typst; \
    wget -q https://github.com/rsms/inter/releases/download/v4.1/Inter-4.1.zip; \
    echo "9883fdd4a49d4fb66bd8177ba6625ef9a64aa45899767dde3d36aa425756b11e  Inter-4.1.zip" | sha256sum -c -; \
    mkdir -p /opt/faktura-fonts; \
    unzip -j -d /opt/faktura-fonts Inter-4.1.zip extras/ttf/Inter-Regular.ttf extras/ttf/Inter-SemiBold.ttf extras/ttf/Inter-Bold.ttf; \
    rm -rf /tmp/typst-* /tmp/Inter-4.1.zip
ENV BRYGGE_TYPST=/usr/local/bin/typst BRYGGE_FAKTURA_FONTS=/opt/faktura-fonts
WORKDIR /app
COPY backend/go.* ./
RUN go mod download
COPY backend/ .
EXPOSE 8080
CMD ["air", "-c", ".air.toml"]
