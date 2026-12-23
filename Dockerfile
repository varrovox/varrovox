# Minimal Go-only image (~25-40 MB RAM idle; ideal for low-resource NAS/Pi hosts or remote cloud workers)
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
COPY LICENSE THIRD_PARTY_NOTICES.md /src/
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-build
ARG TARGETOS
ARG TARGETARCH
ARG VARROVOX_VERSION=dev
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/server/internal/api/dist ./internal/api/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
        -ldflags="-s -w -X github.com/varrovox/varrovox/server/internal/version.Version=${VARROVOX_VERSION}" \
        -o /out/varrovox-server ./cmd/varrovox-server \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
        -ldflags="-s -w -X github.com/varrovox/varrovox/server/internal/version.Version=${VARROVOX_VERSION}" \
        -o /out/vv ./cmd/vv

FROM alpine:3.25 AS server-only
LABEL org.opencontainers.image.source="https://github.com/varrovox/varrovox" \
      org.opencontainers.image.url="https://varrovox.com" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
RUN apk add --no-cache ca-certificates tzdata ffmpeg \
    && adduser -D -u 1000 varrovox
WORKDIR /app
COPY LICENSE THIRD_PARTY_NOTICES.md ./
COPY lexicons/ ./lexicons/
COPY --from=go-build /out/varrovox-server /usr/local/bin/varrovox-server
COPY --from=go-build /out/vv /usr/local/bin/vv
RUN mkdir -p /data && chown varrovox:varrovox /data
ENV HOME=/data \
    XDG_CONFIG_HOME=/data/.config \
    VARROVOX_ADDR=:8080 \
    VARROVOX_ROOT=/app \
    VARROVOX_DATA_DIR=/data
EXPOSE 8080
VOLUME ["/data"]
USER varrovox
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/varrovox-server", "--healthcheck"]
ENTRYPOINT ["/usr/local/bin/varrovox-server"]

# Intel Arc GPU (torch.xpu) build-locally all-in-one image on Ubuntu 24.04 + Intel Level Zero runtime (linux/amd64 only).
# Not published to GHCR because PyTorch XPU wheels bundle third-party Intel ISSL runtime libraries.
# Pin libze-intel-gpu1 and intel-opencl-icd to 25.13: newer builds (>= 25.18) fail zeInit
# on PCIe hosts with 256 MB Small BAR (no BIOS ReBAR), causing torch.xpu.is_available() to be False.
FROM ubuntu:24.04 AS local-worker-xpu
LABEL org.opencontainers.image.source="https://github.com/varrovox/varrovox" \
      org.opencontainers.image.url="https://varrovox.com"
ENV DEBIAN_FRONTEND=noninteractive UV_NO_CACHE=1 PIP_NO_CACHE_DIR=1
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl gpg tzdata ffmpeg espeak-ng \
      python3 python3-venv python3-pip \
    && curl -fsSL https://repositories.intel.com/gpu/intel-graphics.key -o /tmp/intel-graphics.key \
    && echo "2a75e2fc92645f63d39190100969e3b6fe2417b8c9ff0f0bc91951e6d8198888  /tmp/intel-graphics.key" | sha256sum -c - \
    && gpg --dearmor --output /usr/share/keyrings/intel-graphics.gpg < /tmp/intel-graphics.key \
    && rm -f /tmp/intel-graphics.key \
    && echo "deb [arch=amd64 signed-by=/usr/share/keyrings/intel-graphics.gpg] https://repositories.intel.com/gpu/ubuntu noble unified" > /etc/apt/sources.list.d/intel-gpu-noble.list \
    && apt-get update && apt-get install -y --no-install-recommends \
      libze1 \
      libze-intel-gpu1=25.13.33276.22-1133~24.04 \
      intel-opencl-icd=25.13.33276.22-1133~24.04 \
    && rm -rf /var/lib/apt/lists/* \
    && if id -u ubuntu >/dev/null 2>&1; then \
         usermod -l varrovox -d /home/varrovox -m ubuntu && groupmod -n varrovox ubuntu; \
       else \
         useradd -m -u 1000 -U varrovox; \
       fi
WORKDIR /app
COPY pyproject.toml uv.lock ./
RUN python3 -m venv /app/.venv \
    && python3 -m venv /tmp/uv-tools \
    && /tmp/uv-tools/bin/pip install --no-cache-dir "uv>=0.6,<1" \
    && /app/.venv/bin/pip install --no-cache-dir --upgrade pip \
    && TORCH_VER=$(/tmp/uv-tools/bin/uv export --frozen --no-dev --no-hashes --no-emit-project --no-annotate --no-header | sed -n 's/^torch==\([^ ;]*\).*/\1/p' | head -n 1) \
    && test -n "${TORCH_VER}" \
    && /app/.venv/bin/pip install --no-cache-dir "torch==${TORCH_VER}" --index-url https://download.pytorch.org/whl/xpu \
    && /tmp/uv-tools/bin/uv export --frozen --no-dev --no-hashes --no-emit-project --no-annotate --no-header \
        | grep -vE '^(torch|triton|nvidia-|cuda-)' > /tmp/requirements.txt \
    && /app/.venv/bin/pip install --no-cache-dir --no-deps -r /tmp/requirements.txt \
    && rm -rf /tmp/requirements.txt /tmp/uv-tools /root/.cache \
    && curl -fsSL https://github.com/explosion/spacy-models/releases/download/en_core_web_sm-3.8.0/en_core_web_sm-3.8.0-py3-none-any.whl -o /tmp/en_core_web_sm-3.8.0-py3-none-any.whl \
    && echo "1932429db727d4bff3deed6b34cfc05df17794f4a52eeb26cf8928f7c1a0fb85  /tmp/en_core_web_sm-3.8.0-py3-none-any.whl" | sha256sum -c - \
    && /app/.venv/bin/pip install --no-cache-dir --no-deps /tmp/en_core_web_sm-3.8.0-py3-none-any.whl \
    && rm -f /tmp/en_core_web_sm-3.8.0-py3-none-any.whl
COPY README.md LICENSE THIRD_PARTY_NOTICES.md ./
COPY varrovox/ ./varrovox/
COPY lexicons/ ./lexicons/
RUN /app/.venv/bin/pip install --no-cache-dir --no-deps . \
    && mkdir -p /data && chown varrovox:varrovox /data
COPY --from=go-build /out/varrovox-server /usr/local/bin/varrovox-server
COPY --from=go-build /out/vv /usr/local/bin/vv
ENV HOME=/data \
    XDG_CONFIG_HOME=/data/.config \
    PATH="/app/.venv/bin:${PATH}" \
    VARROVOX_ADDR=:8080 \
    VARROVOX_ROOT=/app \
    VARROVOX_DATA_DIR=/data \
    VARROVOX_PYTHON=/app/.venv/bin/python \
    HF_HOME=/data/cache/hf \
    XDG_CACHE_HOME=/data/cache
EXPOSE 8080
VOLUME ["/data"]
# Runs as UID/GID 1000 (varrovox). When mounting /dev/dri, pass host render/video GIDs via --group-add / group_add.
USER varrovox
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/varrovox-server", "--healthcheck"]
ENTRYPOINT ["/usr/local/bin/varrovox-server"]

# Default all-in-one self-hosted image: Go server + on-demand Python Kokoro varrovox worker + ffmpeg (CPU)
FROM python:3.12-slim AS local-worker
LABEL org.opencontainers.image.source="https://github.com/varrovox/varrovox" \
      org.opencontainers.image.url="https://varrovox.com" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
ENV DEBIAN_FRONTEND=noninteractive UV_NO_CACHE=1 PIP_NO_CACHE_DIR=1
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg espeak-ng ca-certificates tzdata && rm -rf /var/lib/apt/lists/* \
    && useradd -m -u 1000 -U varrovox
WORKDIR /app
COPY pyproject.toml uv.lock ./
RUN pip install --no-cache-dir "uv>=0.6,<1" \
    && uv venv /app/.venv \
    && TORCH_VER=$(uv export --frozen --no-dev --no-hashes --no-emit-project --no-annotate --no-header | sed -n 's/^torch==\([^ ;]*\).*/\1/p' | head -n 1) \
    && test -n "${TORCH_VER}" \
    && uv pip install --python /app/.venv/bin/python --no-deps --index-url https://download.pytorch.org/whl/cpu "torch==${TORCH_VER}" \
    && uv export --frozen --no-dev --no-hashes --no-emit-project --no-annotate --no-header \
        | grep -vE '^(torch|triton|nvidia-|cuda-)' > /tmp/requirements.txt \
    && uv pip install --python /app/.venv/bin/python --no-deps -r /tmp/requirements.txt \
    && rm -f /tmp/requirements.txt \
    && python3 -c "import urllib.request; urllib.request.urlretrieve('https://github.com/explosion/spacy-models/releases/download/en_core_web_sm-3.8.0/en_core_web_sm-3.8.0-py3-none-any.whl', '/tmp/en_core_web_sm-3.8.0-py3-none-any.whl')" \
    && echo "1932429db727d4bff3deed6b34cfc05df17794f4a52eeb26cf8928f7c1a0fb85  /tmp/en_core_web_sm-3.8.0-py3-none-any.whl" | sha256sum -c - \
    && uv pip install --python /app/.venv/bin/python --no-deps /tmp/en_core_web_sm-3.8.0-py3-none-any.whl \
    && rm -f /tmp/en_core_web_sm-3.8.0-py3-none-any.whl
COPY README.md LICENSE THIRD_PARTY_NOTICES.md ./
COPY varrovox/ ./varrovox/
COPY lexicons/ ./lexicons/
RUN uv pip install --python /app/.venv/bin/python --no-deps . \
    && mkdir -p /data && chown varrovox:varrovox /data
COPY --from=go-build /out/varrovox-server /usr/local/bin/varrovox-server
COPY --from=go-build /out/vv /usr/local/bin/vv
ENV HOME=/data \
    XDG_CONFIG_HOME=/data/.config \
    PATH="/app/.venv/bin:${PATH}" \
    VARROVOX_ADDR=:8080 \
    VARROVOX_ROOT=/app \
    VARROVOX_DATA_DIR=/data \
    VARROVOX_PYTHON=/app/.venv/bin/python \
    HF_HOME=/data/cache/hf \
    XDG_CACHE_HOME=/data/cache
EXPOSE 8080
VOLUME ["/data"]
USER varrovox
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/varrovox-server", "--healthcheck"]
ENTRYPOINT ["/usr/local/bin/varrovox-server"]
