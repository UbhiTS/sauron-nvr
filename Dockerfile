# Sauron NVR - Multi-Stage Production Dockerfile (linux/amd64 & linux/arm64)
# Lean (<180 MB RAM) for low-power x86/ARM NAS hosts
# with optional local AI accelerators (Coral TPU / NVIDIA / OpenVINO / AVX2 CPU).

FROM golang:1.27-bookworm AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download

COPY server/ ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOAMD64=v1 \
    go build -trimpath -ldflags="-s -w" -o /out/sauron-nvr ./cmd/sauron

# --- Production Runtime ---
FROM debian:bookworm-slim

ARG TARGETARCH=amd64
ARG GO2RTC_VERSION=v1.11.0
ARG GO2RTC_SHA256_AMD64=1929e3f41bbb9dae76e0180a25271f019c66e291aef316e225fd044fbb51686c
ARG GO2RTC_SHA256_ARM64=876cb62cd9140e8bb21db02b4539d44aed5b565bc24996cb94f8b9e87ea035f0

ENV DEBIAN_FRONTEND=noninteractive

# Install tini (PID 1 zombie reaper), FFmpeg, CA certs, curl, tzdata, Intel VAAPI drivers (amd64:
# i965-va-driver-shaders from Debian non-free for Gen8 Braswell/CherryView QuickSync H.264 encode +
# intel-media-va-driver for Gen9+ iHD), and slim Python3 + NumPy/Pillow for optional local AI worker.
RUN if [ "${TARGETARCH}" = "amd64" ] && [ -f /etc/apt/sources.list.d/debian.sources ]; then \
        sed -i 's/Components: main/Components: main contrib non-free non-free-firmware/g' /etc/apt/sources.list.d/debian.sources; \
    fi \
    && apt-get update && apt-get upgrade -y --no-install-recommends \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        ffmpeg \
        tini \
        tzdata \
        python3 \
        python3-numpy \
        python3-pil \
    && if [ "${TARGETARCH}" = "amd64" ]; then \
        apt-get install -y --no-install-recommends i965-va-driver-shaders intel-media-va-driver || \
        apt-get install -y --no-install-recommends i965-va-driver intel-media-va-driver || true; \
       fi \
    && rm -rf /var/lib/apt/lists/*

# Install & SHA-256 verify official go2rtc Linux binary matching $TARGETARCH
RUN case "${TARGETARCH}" in \
        amd64) GO2RTC_SHA="${GO2RTC_SHA256_AMD64}" ;; \
        arm64) GO2RTC_SHA="${GO2RTC_SHA256_ARM64}" ;; \
        *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
    && curl -fsSL "https://github.com/AlexxIT/go2rtc/releases/download/${GO2RTC_VERSION}/go2rtc_linux_${TARGETARCH}" \
        -o /usr/local/bin/go2rtc \
    && echo "${GO2RTC_SHA}  /usr/local/bin/go2rtc" | sha256sum -c - \
    && chmod 0755 /usr/local/bin/go2rtc

WORKDIR /app

# Reject a mixed host, web client or LG package before publishing any image.
RUN --mount=type=bind,target=/release python3 /release/scripts/release.py

COPY --from=builder /out/sauron-nvr /usr/local/bin/sauron-nvr
COPY web/ /app/web/
COPY tv-webos/ /app/tv-webos/
COPY ai/ /app/ai/

RUN mkdir -p /config /data/db /data/recordings/saved /data/saved /data/sprites /data/models /logs

ENV SAURON_PORT=8090 \
    SAURON_CONFIG_DIR=/config \
    SAURON_DATA_DIR=/data \
    SAURON_DB_PATH=/data/db/sauron.db \
    SAURON_RECORDING_DIR=/data/recordings \
    SAURON_EXPORT_DIR=/data/saved \
    SAURON_SPRITES_DIR=/data/sprites \
    SAURON_THUMBS_DIR=/data/sprites/thumbs \
    SAURON_WEB_DIR=/app/web \
    SAURON_TV_DIR=/app/tv-webos \
    SAURON_AI_SCRIPT=/app/ai/sauron_ai.py \
    SAURON_MODELS_DIR=/data/models \
    SAURON_SEGMENT_MINUTES=5 \
    GOMEMLIMIT=140MiB

EXPOSE 8090 1984 8554 8555/tcp 8555/udp

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS "http://127.0.0.1:${SAURON_PORT:-8090}/api/v1/ping" || exit 1

ENTRYPOINT ["/usr/bin/tini", "-s", "--", "/usr/local/bin/sauron-nvr"]
