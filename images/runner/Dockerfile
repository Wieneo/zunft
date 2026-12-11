# Zunft's run image: the runner (`zunft run`), Crush, git, and the toolchains and language
# servers agents use: Go with gopls, Python with basedpyright, shell with bash-language-server
# and shellcheck. The agent runs as a user without privileges. Every version is pinned.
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
ARG CRUSH_VERSION=0.105.0
ARG CRUSH_SHA256_ARM64=3c722c66f374e6fe73c5ecea315eccb261e5ac1e61248fe5c8b583fb8e5292a9
ARG CRUSH_SHA256_AMD64=6ead7a88f2e947213ce80e4cbd3fe39bfabf30de28c1244d81ac05bd38f2e1ad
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
# Go never downloads a toolchain in a run; modules come from Zunft's module proxy only.
ENV GOTOOLCHAIN=local \
	GOFLAGS=-modcacherw \
	CRUSH_DISABLE_METRICS=1

ENTRYPOINT ["zunft", "run"]
