# Zunft: the server and the worker, one binary with the UI embedded. The worker uses git (the git
# proxy, change set checks, pushes after an ack), so the image has it. Every version is pinned.
#
#   docker build -f images/zunft/Dockerfile -t zunft:dev .
#   docker run zunft:dev serve | work | migrate

ARG GO_VERSION=1.27.4
ARG NODE_VERSION=26.14.0
ARG ALPINE_VERSION=3.24.4

# The UI, built once for every platform.
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-fund --no-audit
COPY web/ ./
RUN npm run build

# The binary, cross-compiled for the target platform.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web /web/build ./internal/webui/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
	go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/zunft ./cmd/zunft

FROM alpine:${ALPINE_VERSION}
RUN apk add --no-cache git git-daemon ca-certificates tzdata \
	&& adduser -D -H -u 10001 zunft
COPY --from=build /out/zunft /usr/local/bin/zunft
USER 10001
# 8070: UI, API and MCP. 8071: internal port (model proxy, runs, git and module proxy).
# 9070: metrics and profiling.
EXPOSE 8070 8071 9070
ENTRYPOINT ["zunft"]
CMD ["serve"]
