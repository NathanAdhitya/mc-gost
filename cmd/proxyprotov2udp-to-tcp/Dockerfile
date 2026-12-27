FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY main.go header.go ./
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/proxyprotov2udp-to-tcp main.go header.go

FROM scratch
COPY --from=build /out/proxyprotov2udp-to-tcp /proxyprotov2udp-to-tcp
USER 65532:65532
EXPOSE 25565
ENTRYPOINT ["/proxyprotov2udp-to-tcp"]
