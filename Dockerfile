FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/luma/ ./cmd/luma/
COPY scripts/exporter.go scripts/jellyfin_catalog.py ./scripts/
RUN CGO_ENABLED=0 go build -mod=readonly -trimpath -o /out/luma ./cmd/luma && mkdir -p /empty/library

FROM scratch
COPY --from=build /out/luma /luma
COPY --from=build --chown=65532:65532 /empty/ /state/
USER 65532:65532
EXPOSE 18096
ENTRYPOINT ["/luma"]
CMD ["-container-http", "-local", "/media", "-db", "/state/library/luma.sqlite"]
