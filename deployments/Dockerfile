FROM golang:1.27-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -trimpath -o gemfactory ./cmd/bot

FROM alpine:3.24
ARG CACHEBUST=1
RUN apk upgrade --no-cache && apk add --no-cache \
    ca-certificates \
    tzdata \
    postgresql-client \
    freetype \
    ffmpeg \
    python3 \
    libass \
    font-dejavu \
    nodejs \
    unzip \
    curl

# Lato for burned subtitles; monochrome Noto Emoji (font-noto-emoji CBDT is unusable by libass).
# Fonts pinned to google/fonts@ec62651 to keep builds reproducible.
RUN mkdir -p /usr/share/fonts/lato \
    && curl -fsSL -o /usr/share/fonts/lato/Lato-Regular.ttf \
      https://github.com/google/fonts/raw/ec626514f79f831f1ab848a82114a0ce7e2d6372/ofl/lato/Lato-Regular.ttf \
    && curl -fsSL -o /usr/share/fonts/lato/NotoEmoji.ttf \
      "https://github.com/google/fonts/raw/ec626514f79f831f1ab848a82114a0ce7e2d6372/ofl/notoemoji/NotoEmoji%5Bwght%5D.ttf" \
    && fc-cache -f >/dev/null \
    && addgroup -S app && adduser -S app -G app

# bgutil POT plugin; YouTube gates streams behind PO tokens.
ARG BGUTIL_POT_VERSION=2.0.2
RUN mkdir -p /etc/yt-dlp/plugins \
    && curl -fsSL -o /etc/yt-dlp/plugins/bgutil-ytdlp-pot-provider.zip \
      "https://github.com/Brainicism/bgutil-ytdlp-pot-provider/releases/download/${BGUTIL_POT_VERSION}/bgutil-ytdlp-pot-provider.zip"

# yt-dlp standalone musl binary (nightly, unpinned) in an app-owned dir: the daily
# --update-to nightly writes temp files next to the binary, so /usr/local/bin would fail.
RUN case "$(uname -m)" in aarch64) asset=yt-dlp_musllinux_aarch64 ;; *) asset=yt-dlp_musllinux ;; esac \
    && mkdir -p /app/bin \
    && curl -fsSL -o /app/bin/yt-dlp "https://github.com/yt-dlp/yt-dlp-nightly-builds/releases/latest/download/${asset}" \
    && chmod +x /app/bin/yt-dlp \
    && chown -R app:app /app/bin

ENV PATH="/app/bin:${PATH}"

WORKDIR /app

COPY --from=builder --chown=app:app /app/gemfactory ./
COPY --chown=app:app deployments/start.sh ./start.sh

RUN chmod +x ./start.sh ./gemfactory \
    && mkdir -p /app/data /app/logs \
    && chown -R app:app /app/data /app/logs

USER app

WORKDIR /app

EXPOSE 9090

CMD ["/app/start.sh"]