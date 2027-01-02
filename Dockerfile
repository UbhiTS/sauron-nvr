# Sauron NVR - Multi-Stage Production Dockerfile (linux/amd64 & linux/arm64)
# Default target ("core"): lean recorder, go2rtc, minimal FFmpeg 9.1, web & TV UI (~110-120 MB).
# Optional target ("ai"):  adds slim Python 3 + NumPy/Pillow local AI worker (`--target ai`),
#                          or point the core image at an external worker via SAURON_AI_URL.

# --- 1. Release Alignment Gate (build-only; zero runtime footprint) ---
FROM --platform=$BUILDPLATFORM python:3.13-slim AS release-check
RUN --mount=type=bind,target=/release python3 /release/scripts/release.py && touch /release-verified

# --- 2. Go Server + Verified go2rtc Binary ---
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS go-builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG GO2RTC_VERSION=v1.11.0
ARG GO2RTC_SHA256_AMD64=1929e3f41bbb9dae76e0180a25271f019c66e291aef316e225fd044fbb51686c
ARG GO2RTC_SHA256_ARM64=876cb62cd9140e8bb21db02b4539d44aed5b565bc24996cb94f8b9e87ea035f0

WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download

COPY server/ ./
RUN mkdir -p /out \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} GOAMD64=v1 \
       go build -trimpath -ldflags="-s -w" -o /out/sauron-nvr ./cmd/sauron \
    && case "${TARGETARCH}" in \
        amd64) GO2RTC_SHA="${GO2RTC_SHA256_AMD64}" ;; \
        arm64) GO2RTC_SHA="${GO2RTC_SHA256_ARM64}" ;; \
        *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
       esac \
    && curl -fsSL "https://github.com/AlexxIT/go2rtc/releases/download/${GO2RTC_VERSION}/go2rtc_linux_${TARGETARCH}" \
        -o /out/go2rtc \
    && echo "${GO2RTC_SHA}  /out/go2rtc" | sha256sum -c - \
    && chmod 0755 /out/go2rtc

# --- 3. Minimal Custom FFmpeg 9.1 (Zero VAAPI/X11/LLVM/Mesa/x264/x265/AV1 bloat) ---
FROM --platform=$BUILDPLATFORM debian:bookworm-slim AS ffmpeg-builder

ARG BUILDARCH=amd64
ARG TARGETARCH=amd64
ARG FFMPEG_VERSION=9.1
ARG FFMPEG_SHA256=1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433

ENV DEBIAN_FRONTEND=noninteractive

RUN set -eux; \
    if [ "${TARGETARCH}" = "${BUILDARCH}" ]; then \
        ASM_PKG=""; \
        if [ "${TARGETARCH}" = "amd64" ]; then ASM_PKG="nasm"; fi; \
        apt-get update; \
        apt-get install -y --no-install-recommends \
            build-essential ca-certificates curl pkg-config xz-utils ${ASM_PKG} \
            libopus-dev libssl-dev zlib1g-dev; \
        EXTRA_CONF=""; \
    elif [ "${TARGETARCH}" = "arm64" ]; then \
        dpkg --add-architecture arm64; \
        apt-get update; \
        apt-get install -y --no-install-recommends \
            build-essential crossbuild-essential-arm64 ca-certificates curl pkg-config xz-utils \
            libopus-dev:arm64 libssl-dev:arm64 zlib1g-dev:arm64; \
        EXTRA_CONF="--enable-cross-compile --cross-prefix=aarch64-linux-gnu- --arch=aarch64 --target-os=linux --pkg-config=pkg-config"; \
        export PKG_CONFIG_LIBDIR="/usr/lib/aarch64-linux-gnu/pkgconfig:/usr/share/pkgconfig"; \
    elif [ "${TARGETARCH}" = "amd64" ]; then \
        dpkg --add-architecture amd64; \
        apt-get update; \
        apt-get install -y --no-install-recommends \
            build-essential crossbuild-essential-amd64 ca-certificates curl nasm pkg-config xz-utils \
            libopus-dev:amd64 libssl-dev:amd64 zlib1g-dev:amd64; \
        EXTRA_CONF="--enable-cross-compile --cross-prefix=x86_64-linux-gnu- --arch=x86_64 --target-os=linux --pkg-config=pkg-config"; \
        export PKG_CONFIG_LIBDIR="/usr/lib/x86_64-linux-gnu/pkgconfig:/usr/share/pkgconfig"; \
    else \
        echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1; \
    fi; \
    rm -rf /var/lib/apt/lists/*; \
    mkdir -p /src/ffmpeg /out; \
    curl -fsSL "https://ffmpeg.org/releases/ffmpeg-${FFMPEG_VERSION}.tar.xz" -o /src/ffmpeg.tar.xz; \
    echo "${FFMPEG_SHA256}  /src/ffmpeg.tar.xz" | sha256sum -c -; \
    tar -xJf /src/ffmpeg.tar.xz --strip-components=1 -C /src/ffmpeg; \
    rm -f /src/ffmpeg.tar.xz; \
    cd /src/ffmpeg; \
    ./configure \
        ${EXTRA_CONF} \
        --prefix=/usr/local \
        --enable-version3 \
        --enable-shared \
        --disable-static \
        --enable-small \
        --disable-debug \
        --disable-doc \
        --disable-ffplay \
        --disable-avdevice \
        --disable-autodetect \
        --disable-everything \
        --enable-pthreads \
        --enable-network \
        --enable-zlib \
        --enable-openssl \
        --enable-libopus \
        --enable-decoder=h264,hevc,mjpeg,rawvideo,aac,aac_latm,mp3,opus,libopus,pcm_alaw,pcm_mulaw,pcm_s16le,pcm_s16be,pcm_u8,adpcm_g722,adpcm_g726,adpcm_g726le,adpcm_ima_wav \
        --enable-encoder=mjpeg,rawvideo,aac,libopus,pcm_alaw,pcm_mulaw,pcm_s16le,pcm_s16be,adpcm_g722 \
        --enable-demuxer=rtsp,rtp,sdp,mov,concat,mjpeg,mpjpeg,image2,image2pipe,flv,nut,mpegts,hls,wav,rawvideo,yuv4mpegpipe \
        --enable-muxer=mp4,mov,segment,mjpeg,mpjpeg,image2,image2pipe,flv,nut,mpegts,null,rtp,rtsp,adts,wav,yuv4mpegpipe \
        --enable-parser=h264,hevc,aac,aac_latm,mjpeg,opus,mpegaudio \
        --enable-bsf=h264_mp4toannexb,hevc_mp4toannexb,aac_adtstoasc,extract_extradata,dump_extra \
        --enable-filter=scale,select,aresample,aformat,format,fps,null,anull,transpose,hflip,vflip,crop \
        --enable-protocol=file,pipe,tcp,udp,http,https,tls,rtmp,rtmps,crypto,rtp,srtp,data; \
    make -j"$(nproc)"; \
    make install DESTDIR=/out; \
    rm -rf /out/usr/local/include /out/usr/local/lib/pkgconfig /out/usr/local/share /src/ffmpeg

# --- 4. Shared Lean Production Base ---
FROM debian:bookworm-slim AS core-base

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
    && apt-get upgrade -y --no-install-recommends \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        libopus0 \
        libssl3 \
        tini \
        tzdata \
        zlib1g \
    && rm -rf /var/lib/apt/lists/*

# Enforce release version + LG IPK consistency during build without adding Python to core.
RUN --mount=type=bind,from=release-check,source=/release-verified,target=/tmp/.release-verified \
    test -f /tmp/.release-verified

COPY --from=go-builder /out/sauron-nvr /usr/local/bin/sauron-nvr
COPY --from=go-builder /out/go2rtc /usr/local/bin/go2rtc
COPY --from=ffmpeg-builder /out/usr/local/bin/ /usr/local/bin/
COPY --from=ffmpeg-builder /out/usr/local/lib/ /usr/local/lib/
RUN ldconfig

WORKDIR /app

COPY web/ /app/web/
COPY tv-webos/ /app/tv-webos/
RUN rm -rf /app/tv-webos/dist \
    && mkdir -p /config /data/db /data/recordings/saved /data/saved /data/sprites/thumbs /data/thumbs /data/models /logs

ENV SAURON_PORT=8090 \
    SAURON_CONFIG_DIR=/config \
    SAURON_DATA_DIR=/data \
    SAURON_DB_PATH=/data/db/sauron.db \
    SAURON_RECORDING_DIR=/data/recordings \
    SAURON_EXPORT_DIR=/data/saved \
    SAURON_THUMBS_DIR=/data/sprites/thumbs \
    SAURON_WEB_DIR=/app/web \
    SAURON_TV_DIR=/app/tv-webos \
    SAURON_MODELS_DIR=/data/models \
    SAURON_SEGMENT_MINUTES=5 \
    GOMEMLIMIT=140MiB

EXPOSE 8090 8554 8555/tcp 8555/udp

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/sauron-nvr", "healthcheck"]

ENTRYPOINT ["/usr/bin/tini", "-s", "--", "/usr/local/bin/sauron-nvr"]

# --- 5. Optional Local AI Target (`docker build --target ai .`) ---
FROM core-base AS ai

COPY ai/requirements.txt /tmp/ai-requirements.txt
RUN apt-get update \
    && apt-get install -y --no-install-recommends python3 python3-pip \
    && python3 -m pip install --no-cache-dir --break-system-packages --only-binary=:all: -r /tmp/ai-requirements.txt \
    && apt-get purge -y --auto-remove python3-pip \
    && rm -rf /var/lib/apt/lists/* /tmp/ai-requirements.txt /root/.cache

COPY ai/sauron_ai.py /app/ai/sauron_ai.py
ENV SAURON_AI_SCRIPT=/app/ai/sauron_ai.py

# --- 6. Default Production Target (lean core image) ---
FROM core-base AS core
