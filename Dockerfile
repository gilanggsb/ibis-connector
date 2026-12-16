# Relay image. Build for the VPS (linux/amd64) from any host:
#   docker build --platform linux/amd64 -t relay .
# The builder runs on the build host and cross-compiles (GOOS/GOARCH below),
# so the target stays linux/amd64 regardless of --platform.
FROM --platform=$BUILDPLATFORM golang:1.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/relay ./cmd/relay
RUN mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/relay /relay
# Store and audit log use relative default paths, so WORKDIR is the data dir.
# /data is owned by uid 65532 (nonroot) so a fresh named volume is writable.
COPY --from=build --chown=65532:65532 /out/data /data
WORKDIR /data
USER 65532:65532
EXPOSE 8787
ENTRYPOINT ["/relay"]
CMD ["--listen", "0.0.0.0:8787"]
