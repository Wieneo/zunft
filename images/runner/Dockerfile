# Zunft's run image: the runner (`zunft run`; `zunft fetch` in fetch sandboxes, D99), Crush, git,
# and the toolchains and language servers agents use: Go with gopls, Python with basedpyright,
# shell with bash-language-server and shellcheck. The agent runs as a user without privileges. Every version is pinned.
#
#   make runner-image      (docker build -f images/runner/Dockerfile -t zunft-runner:dev .)

ARG GO_VERSION=1.27.4

FROM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/zunft ./cmd/zunft
RUN CGO_ENABLED=0 GOBIN=/out go install golang.org/x/tools/gopls@v0.24.0

FROM golang:${GO_VERSION}-bookworm
ARG TARGETARCH
ARG CRUSH_VERSION=1.0.0
ARG CRUSH_SHA256_ARM64=5fa575b79f7546bf6a953b3077effd2026c30825ade12c0dfc67150eeff9ab3e
ARG CRUSH_SHA256_AMD64=0f4b5c737e080a6d85dacc7b947523198732b543c89d98b686bf7a1d5dabb99e
ARG BASH_LANGUAGE_SERVER_VERSION=5.8.1
ARG BASEDPYRIGHT_VERSION=1.40.2

RUN apt-get update \
	&& apt-get install -y --no-install-recommends python3 python3-venv shellcheck ripgrep nodejs npm \
	&& rm -rf /var/lib/apt/lists/*

RUN npm install --global --no-fund --no-audit \
		bash-language-server@${BASH_LANGUAGE_SERVER_VERSION} basedpyright@${BASEDPYRIGHT_VERSION} \
	&& npm cache clean --force

RUN set -e; \
	case "${TARGETARCH}" in \
		arm64) arch=arm64; sum="${CRUSH_SHA256_ARM64}" ;; \
		amd64) arch=x86_64; sum="${CRUSH_SHA256_AMD64}" ;; \
		*) echo "unsupported architecture ${TARGETARCH}"; exit 1 ;; \
	esac; \
	file="crush_${CRUSH_VERSION}_Linux_${arch}"; \
	curl -fsSL -o /tmp/crush.tgz "https://github.com/charmbracelet/crush/releases/download/v${CRUSH_VERSION}/${file}.tar.gz"; \
	echo "${sum}  /tmp/crush.tgz" | sha256sum -c -; \
	tar -xzf /tmp/crush.tgz -C /tmp; \
	install -m 0755 "/tmp/${file}/crush" /usr/local/bin/crush; \
	rm -rf /tmp/crush.tgz "/tmp/${file}"

COPY --from=build /out/zunft /out/gopls /usr/local/bin/

RUN useradd --create-home --uid 10001 agent
USER agent
WORKDIR /home/agent
# Runs have no internet; a fetch sandbox installs what a run asks for and sends back what its
# command wrote under the home directory (D99). So tools keep what they download there: Go's
# module cache (and the toolchains it downloads) too, instead of the base image's /go.
ENV GOPATH=/home/agent/go \
	PATH=/home/agent/go/bin:$PATH \
	CRUSH_DISABLE_METRICS=1

ENTRYPOINT ["zunft", "run"]
