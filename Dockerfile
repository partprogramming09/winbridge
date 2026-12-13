# Builds the WinBridge agent for Linux so an MCP client can connect and list its tools. The agent drives a Windows
# desktop; in this image the desktop tools return "unsupported", while Diagnose, Processes and Files (one read-only
# folder) work.
FROM golang:1.25 AS build
WORKDIR /src
COPY agent/go.mod agent/go.sum ./
RUN go mod download
COPY agent/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/winbridge-agent ./cmd/winbridge-agent \
 && mkdir -p /out/srv/winbridge/files

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/winbridge-agent /usr/local/bin/winbridge-agent
COPY --from=build --chown=nonroot:nonroot /out/srv /srv
COPY docker/demo.toml /etc/winbridge/config.toml
EXPOSE 8090
# The key is never baked in: start with -e WINREMOTE_AUTH_KEY=<a long random value>. Clients send it as a Bearer token
# to http://<host>:8090/mcp (streamable HTTP).
ENTRYPOINT ["/usr/local/bin/winbridge-agent", "--config", "/etc/winbridge/config.toml"]
