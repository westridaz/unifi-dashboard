# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X github.com/westridaz/unifi-dashboard/internal/version.Version=${VERSION}" -o /out/unifi-dashboard ./cmd/unifi-dashboard \
 && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/unifi-dashboard /unifi-dashboard
COPY --from=build --chown=65532:65532 /out/data /data
ENV DATA_DIR=/data LISTEN=:8080
VOLUME /data
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/unifi-dashboard", "healthcheck"]
ENTRYPOINT ["/unifi-dashboard"]
