# Build from the Luminyra workspace root, so that quay compiles against the
# local libraries listed in go.work rather than published releases:
#
#	make image
#	docker build -f quay/Dockerfile ..        (from the quay directory)
#
# Dockerfile.dockerignore keeps the rest of the workspace out of the context.
FROM golang:1.27.5-trixie AS build

ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
ENV CGO_ENABLED=0

WORKDIR /src
COPY . .
WORKDIR /src/quay
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -o /out/quay ./cmd/quay

FROM gcr.io/distroless/static-debian13:nonroot

COPY --from=build /out/quay /quay
USER 65532:65532
EXPOSE 8080/tcp 8443/tcp 9901/tcp
ENTRYPOINT ["/quay"]
CMD ["-config", "/etc/quay/quay.yaml"]
