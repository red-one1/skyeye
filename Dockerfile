ARG SKYEYE_VERSION
FROM golang:1.27.5 AS builder
RUN apt-get update && apt-get install -y \
    git \
    make \
    cmake \
    lsb-release \
    gcc \
    libopus-dev \
    libsoxr-dev \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /skyeye
COPY third_party third_party
COPY Makefile Makefile
RUN make whisper
COPY go.mod go.mod
COPY go.sum go.sum
RUN go mod download -x
COPY cmd cmd
COPY internal internal
COPY pkg pkg
RUN make skyeye
RUN make skyeye-scaler

FROM debian:trixie-slim AS base
# upgrade first: pick up Debian security fixes newer than the base image
RUN apt-get update && apt-get upgrade -y && apt-get install -y \
    ca-certificates \
    libopus0 \
    libsoxr0 \
    && rm -rf /var/lib/apt/lists/*

# Runtime libraries skyeye needs that distroless/cc lacks (it already has glibc, libstdc++, libgcc_s,
# libgomp and CA certificates). Their dpkg status entries go to status.d, as distroless does for its
# own packages, so image scanners still see them.
FROM debian:trixie-slim AS skyeye-libs
RUN apt-get update && apt-get install -y --no-install-recommends libopus0 libsoxr0 \
    && mkdir -p /out/var/lib/dpkg/status.d \
    && for p in libopus0 libsoxr0; do \
         dpkg-query -L "$p" | grep '\.so' | xargs cp -a --parents -t /out \
         && dpkg-query -s "$p" > "/out/var/lib/dpkg/status.d/$p" \
         && cp "/var/lib/dpkg/info/$p:$(dpkg --print-architecture).md5sums" "/out/var/lib/dpkg/status.d/$p.md5sums"; \
       done

# No shell or package manager: only what the binary loads. Runs as uid 65532 by default.
FROM gcr.io/distroless/cc-debian13:nonroot@sha256:147226966a55b5d45e282d5c504872f2b0abcc2ef2a3a7eba44f8e175f872bdd AS skyeye
COPY --from=skyeye-libs /out/ /
COPY --from=builder /skyeye/skyeye /opt/skyeye/bin/skyeye
ENTRYPOINT ["/opt/skyeye/bin/skyeye"]

FROM base AS skyeye-scaler
COPY --from=builder /skyeye/skyeye-scaler /opt/skyeye/bin/skyeye-scaler
ENTRYPOINT ["/opt/skyeye/bin/skyeye-scaler"]

FROM builder AS builder-vulkan
RUN apt-get update && apt-get install -y \
    libvulkan-dev \
    glslc \
    spirv-headers \
    && rm -rf /var/lib/apt/lists/*
RUN make whisper GGML_VULKAN=1
RUN make skyeye-vulkan

FROM base AS skyeye-vulkan
# libvulkan1: Vulkan loader. mesa-vulkan-drivers: Vulkan ICDs for AMD/Intel GPUs
# passed in with --device /dev/dri. NVIDIA users don't need it: the NVIDIA
# container toolkit injects NVIDIA's own ICD. Unused ICDs are harmless.
RUN apt-get update && apt-get install -y \
    libvulkan1 \
    mesa-vulkan-drivers \
    && rm -rf /var/lib/apt/lists/*
COPY --from=builder-vulkan /skyeye/skyeye-vulkan /opt/skyeye/bin/skyeye
ENTRYPOINT ["/opt/skyeye/bin/skyeye"]
