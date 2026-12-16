FROM alpine:latest
LABEL maintainer="aetaric@gmail.com"
COPY checkrr /checkrr
RUN apk add ffmpeg
RUN apk add tzdata
RUN apk add \
        # intel broadwell and newer
        intel-media-driver mesa-vulkan-intel \
        # intel older than broadwell
        libva-intel-driver \
        # AMD
        mesa-va-gallium mesa-vulkan-ati
WORKDIR "/"
ENTRYPOINT [ "/checkrr" ]
