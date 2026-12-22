# mediagen in a container: `mediagen serve` with the library at /library.
#   docker build -t mediagen .                       # distroless, no ffmpeg
#   docker build --target ffmpeg -t mediagen:ffmpeg . # adds ffmpeg for exports
#   docker run -p 8370:8370 -v ~/mediagen:/library -e ELEVENLABS_API_KEY -e OPENAI_API_KEY -e GEMINI_API_KEY mediagen
# `mediagen help web` explains the settings.

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/mediagen . && mkdir /out/library

FROM alpine:3.22 AS ffmpeg
RUN apk add --no-cache ffmpeg ca-certificates && adduser -D -u 10001 mediagen && mkdir /library && chown mediagen /library
COPY --from=build /out/mediagen /usr/local/bin/mediagen
ENV MEDIAGEN_OUTPUT_DIR=/library MEDIAGEN_WEB_LISTEN=:8370
USER mediagen
VOLUME /library
EXPOSE 8370
ENTRYPOINT ["mediagen"]
CMD ["serve"]

FROM gcr.io/distroless/static-debian12:nonroot AS default
COPY --from=build /out/mediagen /usr/local/bin/mediagen
COPY --from=build --chown=65532:65532 /out/library /library
ENV MEDIAGEN_OUTPUT_DIR=/library MEDIAGEN_WEB_LISTEN=:8370
VOLUME /library
EXPOSE 8370
ENTRYPOINT ["mediagen"]
CMD ["serve"]
