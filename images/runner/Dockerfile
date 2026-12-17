# Zunft's run image: the runner (`zunft run`; `zunft fetch` in fetch sandboxes, D99), OpenCode,
# git, and the toolchains and language servers agents use: Go with gopls, Python with pip and basedpyright,
# shell with bash-language-server and shellcheck. Small universal inspection tools that every run needs
# regardless of the repository complete it: jq, yq (mikefarah, not Debian's jq-wrapping yq), yamllint
# and shfmt. The agent runs as a user without privileges. Every version is pinned.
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
RUN CGO_ENABLED=0 GOBIN=/out go install github.com/mikefarah/yq/v4@v4.55.1
RUN CGO_ENABLED=0 GOBIN=/out go install mvdan.cc/sh/v3/cmd/shfmt@v3.15.0

FROM golang:${GO_VERSION}-bookworm
ARG TARGETARCH
ARG OPENCODE_VERSION=2.5.1
ARG OPENCODE_SHA256_ARM64=6afc1b953127381518082622e338aec53d4f11f4840d99c3123e3b8845f23372
ARG OPENCODE_SHA256_AMD64=44fb9fb3de611c98ea42a1f5b5fc016952044f69afafd392b86f867b64291def
ARG BASH_LANGUAGE_SERVER_VERSION=5.8.1
ARG BASEDPYRIGHT_VERSION=1.40.2

RUN apt-get update \
	&& apt-get install -y --no-install-recommends python3 python3-venv python3-pip shellcheck ripgrep jq yamllint nodejs npm \
	&& rm -rf /var/lib/apt/lists/*

RUN npm install --global --no-fund --no-audit \
		bash-language-server@${BASH_LANGUAGE_SERVER_VERSION} basedpyright@${BASEDPYRIGHT_VERSION} \
	&& npm cache clean --force

RUN set -e; \
	case "${TARGETARCH}" in \
		arm64) file=opencode-linux-arm64.tar.gz; sum="${OPENCODE_SHA256_ARM64}" ;; \
		amd64) file=opencode-linux-x64.tar.gz; sum="${OPENCODE_SHA256_AMD64}" ;; \
		*) echo "unsupported architecture ${TARGETARCH}"; exit 1 ;; \
	esac; \
	curl -fsSL -o /tmp/opencode.tar.gz "https://github.com/anomalyco/opencode/releases/download/v${OPENCODE_VERSION}/${file}"; \
	echo "${sum}  /tmp/opencode.tar.gz" | sha256sum -c -; \
	tar -xzf /tmp/opencode.tar.gz -C /usr/local/bin; \
	rm -f /tmp/opencode.tar.gz

COPY --from=build /out/zunft /out/gopls /out/yq /out/shfmt /usr/local/bin/

RUN useradd --create-home --uid 10001 agent
USER agent
WORKDIR /home/agent
# Runs have no internet; a fetch sandbox installs what a run asks for and sends back what its
# command wrote under the home directory (D99). So tools keep what they download there: Go's
# module cache (and the toolchains it downloads) too, instead of the base image's /go.
ENV GOPATH=/home/agent/go \
	PATH=/home/agent/go/bin:/home/agent/.local/bin:$PATH
# pip outside a virtual environment installs into the agent's home too (~/.local, with the scripts
# of packages in ~/.local/bin). Debian marks its Python as managed by apt, and pip then refuses
# even that; the agent can't write to the system's packages anyway.
ENV PIP_BREAK_SYSTEM_PACKAGES=1

ENTRYPOINT ["zunft", "run"]
