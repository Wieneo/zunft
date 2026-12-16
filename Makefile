# deploy/dev.local.env, when there is one, overrides deploy/dev.env on this machine (it isn't in
# git), e.g. for a model on another machine: see deploy/dev.local.env.example.
DEV_LOCAL := $(wildcard deploy/dev.local.env)
COMPOSE := docker compose -f deploy/docker-compose.yml $(addprefix --env-file ,$(DEV_LOCAL))
DEV_ENV := set -a && . deploy/dev.env $(addprefix && . ,$(DEV_LOCAL)) && set +a
SQLC := go tool -modfile=tools/go.mod sqlc

.PHONY: help generate dev-services dev-stop dev-api dev-fresh dev-web e2e reset-db reset-all web build runner-image test test-go test-web lint clean

help: ## Show targets
	@grep -E '^[a-z0-9-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'

generate: ## Regenerate sqlc code, the OpenAPI spec and the TypeScript API types
	$(SQLC) generate
	go run ./cmd/zunft openapi > api/openapi.json
	cd web && npm run generate:api

dev-services: ## Start Postgres (pgvector), Keycloak and Mem0 (needs Ollama, here or on another machine; see Choose a model in the docs)
	$(COMPOSE) up -d --build --wait

dev-stop: ## Stop the dev services and any agent runs a killed dev-api left behind; all data stays (dev-services starts them again)
	@ids=$$(docker ps -aq --filter label=zunft.run; docker ps -aq --filter label=zunft.fetch); \
		[ -z "$$ids" ] || docker rm -f $$ids
	$(COMPOSE) stop

dev-api: ## Run server and worker in one process against the dev services (:8070)
	$(DEV_ENV) && go run ./cmd/zunft dev

dev-fresh: ## Empty the dev database, run dev-api and add the example repositories (podinfo, and Flux's example that deploys it) for Zunft to take over (instead of dev-api; needs dev-services and dev-web)
	@if curl -s -o /dev/null --max-time 2 http://localhost:8070/healthz; then \
		echo "Zunft already runs on :8070: stop make dev-api first."; exit 1; fi
	$(MAKE) reset-db
	python3 scripts/examples.py --wait 900 & $(DEV_ENV) && go run ./cmd/zunft dev

dev-web: ## Run the Vite dev server (:5175, proxies to :8070)
	cd web && { test -d node_modules || npm ci; } && npm run dev

e2e: ## Drive Zunft end to end with its model: SCENARIO=qa (default), engineer, architect, finding or all (needs dev-services, dev-api and dev-web; see Develop Zunft in the docs)
	python3 scripts/e2e.py --scenario $(or $(SCENARIO),qa)

reset-db: ## Empty the dev database, memory included (all local Zunft data is lost)
	$(COMPOSE) exec postgres psql -U zunft -d postgres -q \
		-c 'DROP DATABASE IF EXISTS zunft WITH (FORCE)' -c 'CREATE DATABASE zunft'
	$(COMPOSE) up -d --force-recreate --wait mem0

reset-all: ## Reset Postgres, Keycloak and Mem0 (all local data is lost)
	$(COMPOSE) down -v
	$(COMPOSE) up -d --build --wait

web: ## Build the SvelteKit app and stage it for embedding (internal/webui/dist)
	cd web && { test -d node_modules || npm ci; } && npm run build
	find internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
	cp -R web/build/. internal/webui/dist/

build: web ## Build the single binary into bin/zunft
	go build -trimpath -ldflags "-s -w" -o bin/zunft ./cmd/zunft

runner-image: ## Build the image agent runs use (OpenCode, git, Go, Python, language servers)
	docker build -f images/runner/Dockerfile -t zunft-runner:dev .

image: ## Build Zunft's image (server and worker, UI embedded)
	docker build -f images/zunft/Dockerfile -t zunft:dev .

KIND := kind-zunft
KIND_TAG := dev-$(shell date +%s)
# KIND_DB=cnpg: the database as a CloudNativePG cluster (the operator is installed first) instead
# of the Postgres from deploy/kind/services.yaml.
KIND_DB ?= postgres
CNPG_VERSION := 1.30.2

kind-up: ## Deploy the Helm chart to a local kind cluster: http://localhost:8090 (lena / password)
	kind get clusters | grep -qx zunft || kind create cluster --config deploy/kind/cluster.yaml
	docker build -f images/zunft/Dockerfile --build-arg VERSION=$(KIND_TAG) -t zunft:$(KIND_TAG) .
	docker build -t zunft-mem0:$(KIND_TAG) mem0
	docker build -f images/runner/Dockerfile -t zunft-runner:$(KIND_TAG) .
	@# Streamed into the node, unlike kind load, which first writes an archive to the host's disk.
	for img in zunft:$(KIND_TAG) zunft-mem0:$(KIND_TAG) zunft-runner:$(KIND_TAG); do \
		docker save $$img | docker exec -i zunft-control-plane \
			ctr --namespace=k8s.io images import --digests --snapshotter=overlayfs - || exit 1; \
	done
	kubectl --context $(KIND) create namespace zunft --dry-run=client -o yaml | kubectl --context $(KIND) apply -f -
	kubectl --context $(KIND) -n zunft create configmap keycloak-realm --from-file=deploy/keycloak/zunft-realm.json \
		--dry-run=client -o yaml | kubectl --context $(KIND) apply -f -
	kubectl --context $(KIND) -n zunft apply -f deploy/kind/services.yaml
	kubectl --context $(KIND) -n zunft rollout status deploy/postgres deploy/keycloak --timeout=10m
	@if [ "$(KIND_DB)" = cnpg ]; then \
		kubectl --context $(KIND) apply --server-side \
			-f https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v$(CNPG_VERSION)/cnpg-$(CNPG_VERSION).yaml && \
		kubectl --context $(KIND) -n cnpg-system rollout status deploy/cnpg-controller-manager --timeout=5m; \
	fi
	helm upgrade --install zunft deploy/helm/zunft --kube-context $(KIND) -n zunft -f deploy/kind/values.yaml \
		--set image.tag=$(KIND_TAG) --set mem0.image.tag=$(KIND_TAG) --set runs.image.tag=$(KIND_TAG) \
		--set "server.hostAliases[0].ip=$$(kubectl --context $(KIND) -n zunft get svc keycloak -o jsonpath='{.spec.clusterIP}')" \
		--set "server.hostAliases[0].hostnames[0]=keycloak.localtest.me" \
		$(if $(filter cnpg,$(KIND_DB)),--set postgres.cnpg.enabled=true --set postgres.cnpg.instances=1 --set postgres.cnpg.storage.size=2Gi) \
		--wait --timeout 15m

kind-down: ## Delete the local kind cluster
	kind delete cluster --name zunft

test: test-go test-web ## Run all tests

test-go: ## Go unit and integration tests (integration tests need Docker)
	go test ./cmd/... ./internal/...

test-web: ## Type-check the frontend and run its unit tests
	cd web && npm run check && npm test

lint: ## Lint Go and frontend code
	@test -z "$$(gofmt -l cmd internal)" || { echo "gofmt needed:"; gofmt -l cmd internal; exit 1; }
	go vet ./cmd/... ./internal/...
	cd web && npm run lint

clean: ## Remove build output
	rm -rf bin web/build
	find internal/webui/dist -mindepth 1 ! -name .gitkeep -delete
