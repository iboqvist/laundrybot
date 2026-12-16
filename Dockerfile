# Headless laundrybot (--watch) for servers. The TUI needs a terminal, so the
# container always runs the headless poller.
FROM docker.io/library/golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/laundrybot ./cmd/laundrybot

FROM gcr.io/distroless/base-debian12:nonroot
COPY --from=build /out/laundrybot /usr/local/bin/laundrybot
# Slot times are local to the portal; keep the container on Swedish time.
ENV TZ=Europe/Stockholm \
    LAUNDRYBOT_CONFIG_DIR=/config
ENTRYPOINT ["/usr/local/bin/laundrybot"]
CMD ["--watch"]
