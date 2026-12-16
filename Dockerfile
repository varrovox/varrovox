# Minimal Go-only image (~25-40 MB RAM idle; ideal for low-resource NAS/Pi hosts or remote cloud workers)
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS go-build
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/server/internal/api/dist ./internal/api/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/varrovox-server ./cmd/varrovox-server \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/vv ./cmd/vv

FROM alpine:3.21 AS server-only
RUN apk add --no-cache ca-certificates tzdata ffmpeg
WORKDIR /app
COPY LICENSE ./
COPY lexicons/ ./lexicons/
COPY --from=go-build /out/varrovox-server /usr/local/bin/varrovox-server
COPY --from=go-build /out/vv /usr/local/bin/vv
ENV VARROVOX_ROOT=/app VARROVOX_DATA_DIR=/data
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/varrovox-server"]

# All-in-one self-hosted image: Go server + on-demand Python Kokoro varrovox worker + ffmpeg (CPU)
FROM python:3.12-slim AS local-worker
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg espeak-ng ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY pyproject.toml uv.lock README.md LICENSE ./
RUN pip install --no-cache-dir uv && uv sync --frozen --no-dev --no-install-project \
    && /app/.venv/bin/python -m spacy download en_core_web_sm
COPY varrovox/ ./varrovox/
COPY lexicons/ ./lexicons/
RUN uv sync --frozen --no-dev --no-editable --inexact
COPY --from=go-build /out/varrovox-server /usr/local/bin/varrovox-server
COPY --from=go-build /out/vv /usr/local/bin/vv
ENV VARROVOX_ROOT=/app \
    VARROVOX_DATA_DIR=/data \
    VARROVOX_PYTHON=/app/.venv/bin/python \
    HF_HOME=/data/cache/hf \
    XDG_CACHE_HOME=/data/cache
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/varrovox-server"]

# Intel Arc GPU (torch.xpu) all-in-one image on Ubuntu 24.04 + Intel Level Zero runtime
# Pin libze-intel-gpu1 and intel-opencl-icd to 25.13: newer builds (>= 25.18) fail zeInit
# on PCIe hosts with 256 MB Small BAR (no BIOS ReBAR), causing torch.xpu.is_available() to be False.
FROM ubuntu:24.04 AS local-worker-xpu
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl gpg ffmpeg espeak-ng \
      python3 python3-venv python3-pip \
    && curl -fsSL https://repositories.intel.com/gpu/intel-graphics.key | gpg --dearmor --output /usr/share/keyrings/intel-graphics.gpg \
    && echo "deb [arch=amd64 signed-by=/usr/share/keyrings/intel-graphics.gpg] https://repositories.intel.com/gpu/ubuntu noble unified" > /etc/apt/sources.list.d/intel-gpu-noble.list \
    && apt-get update && apt-get install -y --no-install-recommends \
      libze1 \
      libze-intel-gpu1=25.13.33276.22-1133~24.04 \
      intel-opencl-icd=25.13.33276.22-1133~24.04 \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY pyproject.toml README.md LICENSE ./
RUN python3 -m venv /app/.venv \
    && /app/.venv/bin/pip install --no-cache-dir --upgrade pip \
    && /app/.venv/bin/pip install --no-cache-dir torch --index-url https://download.pytorch.org/whl/xpu \
    && /app/.venv/bin/python -c "import torch; print('torch==' + torch.__version__)" > /tmp/torch-xpu-constraint.txt \
    && /app/.venv/bin/python -c "import tomllib; print('\n'.join(tomllib.load(open('pyproject.toml', 'rb'))['project']['dependencies']))" > /tmp/requirements.txt \
    && /app/.venv/bin/pip install --no-cache-dir -c /tmp/torch-xpu-constraint.txt --extra-index-url https://download.pytorch.org/whl/xpu -r /tmp/requirements.txt \
    && rm -f /tmp/torch-xpu-constraint.txt /tmp/requirements.txt \
    && /app/.venv/bin/python -m spacy download en_core_web_sm
COPY varrovox/ ./varrovox/
COPY lexicons/ ./lexicons/
RUN /app/.venv/bin/pip install --no-cache-dir --no-deps .
COPY --from=go-build /out/varrovox-server /usr/local/bin/varrovox-server
COPY --from=go-build /out/vv /usr/local/bin/vv
ENV VARROVOX_ROOT=/app \
    VARROVOX_DATA_DIR=/data \
    VARROVOX_PYTHON=/app/.venv/bin/python \
    HF_HOME=/data/cache/hf \
    XDG_CACHE_HOME=/data/cache
EXPOSE 8080
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/varrovox-server"]
