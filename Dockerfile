FROM alpine:latest
LABEL maintainer="aetaric@gmail.com"
COPY checkrr /checkrr
RUN apk add ffmpeg
RUN apk add tzdata

ARG TARGETARCH
RUN DRIVERS="mesa-va-gallium mesa-vulkan-ati" \
 && case "${TARGETARCH}" in \
        amd64) DRIVERS="${DRIVERS} intel-media-driver mesa-vulkan-intel libva-intel-driver" ;; \
        arm64) DRIVERS="${DRIVERS} mesa-vulkan-intel" ;; \
    esac \
 && apk add ${DRIVERS}

WORKDIR "/"
ENTRYPOINT [ "/checkrr" ]
