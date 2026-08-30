# Build a static binary, then ship it on a minimal base.
FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/alertroster-ari ./cmd/alertroster-ari

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/alertroster-ari /usr/local/bin/alertroster-ari
# config.yaml is expected to be mounted at /etc/alertroster-ari/config.yaml
ENTRYPOINT ["/usr/local/bin/alertroster-ari", "-config", "/etc/alertroster-ari/config.yaml"]
