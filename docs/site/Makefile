export WERF_PLATFORM=linux/amd64

# The Go images take GOPROXY and GOSUMDB as werf secrets from the environment,
# and werf fails when either variable is not set. A pipeline sets them; by hand
# the public Go proxy and checksum database are the defaults.
ifeq ($(strip $(GOPROXY)),)
export GOPROXY := https://proxy.golang.org/
endif
ifeq ($(strip $(GOSUMDB)),)
export GOSUMDB := sum.golang.org
endif

.DEFAULT_GOAL := help

ROOT_DIR := ../..
WERF_BIN := $(ROOT_DIR)/bin/werf
MODULE_PATH ?=
HUGO_IMAGE ?= ghcr.io/gohugoio/hugo:v0.170.1
AI_EXPORT_SRC ?= backends/docs-builder-template

WERF_REPO ?= :local
ifeq ($(USE_LOCALHOST_REPO),1)
WERF_REPO := localhost:4999/docs
endif

##@ Main

# The header stage installs packages from the private npm registry on fox, and
# its token is the werf secret CI_JOB_TOKEN. A pipeline has one; by hand it
# comes from FOX_NPM_TOKEN, the registry's read-only deploy token (README.md,
# Site header).
up dev external-module: export CI_JOB_TOKEN ?= $(FOX_NPM_TOKEN)

# Without a token the header comes from the snapshot kept in the repository
# (_tools/islandkit/snapshot), which may be older than the pinned version.
ifeq ($(strip $(CI_JOB_TOKEN)$(FOX_NPM_TOKEN)),)
up dev external-module: export DOCS_ISLANDKIT_SNAPSHOT ?= 1
endif

up: werf-bin ## Start documentation containers in a werf watch mode (rebuilding on a commit)
		##~ Options: [USE_LOCALHOST_REPO=1]
		@if [ "$(USE_LOCALHOST_REPO)" = "1" ]; then \
			$(MAKE) registry; \
			echo "\nStarting documentation in a watch mode using $(WERF_REPO) registry..."; \
		else \
			echo "\nStarting documentation in a watch mode using local docker images store..."; \
		fi
		@echo -n "\nwerf: "; $(WERF_BIN) version
		@$(WERF_BIN) compose up --follow --docker-compose-command-options='-d --force-recreate' --env local --repo $(WERF_REPO)

dev: werf-bin ## Start documentation containers in a werf watch mode (rebuilding on any documentation changes)
		##~ Options: [USE_LOCALHOST_REPO=1]
		@if [ "$(USE_LOCALHOST_REPO)" = "1" ]; then \
			$(MAKE) registry; \
			echo "\nStarting documentation in a DEV watch mode using $(WERF_REPO) registry..."; \
		else \
			echo "\nStarting documentation in a DEV watch mode using local docker images store..."; \
		fi
		@echo -n "\nwerf: "; $(WERF_BIN) version
		@$(WERF_BIN) compose up --follow --docker-compose-command-options='-d --force-recreate' --dev --env development --repo $(WERF_REPO)

external-module: werf-bin ## Serve the documentation of a module repository with the local portal, rendered anew on every change
		##~ Options: MODULE_PATH=/path/to/module-repository (or a directory of module repositories) [USE_LOCALHOST_REPO=1]
		##~ docs-builder (the builder container) renders the modules under MODULE_PATH as on the public
		##~ site; edit the files of the module and reload the page a few seconds later.
		@test -n "$(MODULE_PATH)" || { echo "MODULE_PATH is required: a module repository (module.yaml, docs/), or a directory of them" >&2; exit 1; }
		@test -d "$(MODULE_PATH)" || { echo "MODULE_PATH is not a directory: $(MODULE_PATH)" >&2; exit 1; }
		@if [ "$(USE_LOCALHOST_REPO)" = "1" ]; then \
			$(MAKE) registry; \
			echo "\nStarting the documentation of $(MODULE_PATH) using $(WERF_REPO) registry..."; \
		else \
			echo "\nStarting the documentation of $(MODULE_PATH) using local docker images store..."; \
		fi
		@$(MAKE) free-port-80
		@echo -n "\nwerf: "; $(WERF_BIN) version
		@MODULE_PATH="$(abspath $(MODULE_PATH))" $(WERF_BIN) compose up --follow --docker-compose-command-options='-d --force-recreate' --dev --env development --repo $(WERF_REPO)

ai-export: ## Generate the AI export (per-page .md, external-llms.txt, external-corpus.json) for external modules
		##~ Options: [AI_EXPORT_SRC=backends/docs-builder-template] [HUGO_IMAGE=ghcr.io/gohugoio/hugo:vX.Y.Z]
		##~ Expects a prepared content/modules + data/modules tree in AI_EXPORT_SRC.
		##~ In a cluster the same code runs inside docs-builder; here Hugo and the
		##~ exporter are invoked directly, so no docs-builder container is needed.
		@test -f "$(AI_EXPORT_SRC)/data/modules/channels.yaml" || \
			{ echo "$(AI_EXPORT_SRC)/data/modules/channels.yaml is missing: modules without a channel are not exported." >&2; exit 1; }
		docker run --rm \
			--user "$(shell id -u):$(shell id -g)" \
			--volume "$(abspath $(AI_EXPORT_SRC)):/src" \
			--workdir /src \
			--entrypoint hugo \
			$(HUGO_IMAGE) \
			--noBuildLock --source /src --destination /src/public --environment production
		cd backends/docs-builder && go run ./cmd/aiexport --public "$(abspath $(AI_EXPORT_SRC))/public"

islandkit-snapshot: ## Update the islandKit snapshot: the islands of a build without a registry token
		##~ Needs node and FOX_NPM_TOKEN, or npm set up for the private registry (README.md, Site header).
		##~ Commit the result: _tools/islandkit/snapshot.
		node _tools/islandkit/snapshot.mjs

##@ Helpers

werf-bin: ## Install/update werf binary from root Makefile
		$(MAKE) -C $(ROOT_DIR) bin/werf

registry: ## Start local Docker registry on localhost:4999
		@if [ -z "$$(docker ps --filter name=registry --format '{{.Names}}')" ]; then \
			docker rm -f registry 2>/dev/null 1>/dev/null; \
			docker run -d -p 4999:5000 -e REGISTRY_STORAGE_DELETE_ENABLED=true --restart=always --name registry registry:2; \
			echo "✅ Local Docker registry started on port 4999"; \
		else \
			echo "ℹ️ Local Docker registry is already running"; \
		fi;

.PHONY:
registry-down: ## Stop and remove local Docker registry
		docker rm -f registry; docker volume prune -fa

free-port-80: ## Stop Docker containers that publish host port 80
		@containers="$$(docker ps --filter publish=80 --format '{{.ID}} {{.Names}}')"; \
		if [ -n "$$containers" ]; then \
			echo "Stopping Docker containers that use host port 80:"; \
			printf '%s\n' "$$containers" | while IFS= read -r line; do \
				id="$${line%% *}"; \
				name="$${line#* }"; \
				echo "  - $$name ($$id)"; \
				docker stop "$$id" >/dev/null; \
			done; \
		else \
			echo "No Docker containers use host port 80."; \
		fi; \
		if command -v python3 >/dev/null 2>&1; then \
			if ! python3 -c 'import socket; s=socket.socket(socket.AF_INET, socket.SOCK_STREAM); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(("0.0.0.0", 80)); s.close()' >/dev/null 2>&1; then \
				echo "Port 80 is still busy. It is likely occupied by a non-Docker process on the host."; \
			fi; \
		else \
			echo "python3 is not available, skipping host-level port 80 check."; \
		fi

clean: werf-bin ## Clean up werf artifacts in localhost repo mode
		##~ Options: USE_LOCALHOST_REPO=1
		@if [ "$(USE_LOCALHOST_REPO)" = "1" ]; then \
			$(MAKE) registry; \
			$(WERF_BIN) cleanup --env local --repo $(WERF_REPO) --without-kube; \
		else \
			echo "Cleanup can be used only with images repo. Set USE_LOCALHOST_REPO=1 to use cleanup with the local registry."; \
		fi

down: ## Stop and remove all site containers and networks
		docker rm -f site-site-1 site_site_1 site-router-1  site_router_1  site-front-1 site_front_1 site-frontend-1 site_frontend_1 site-builder-1 site_builder_1 2>/dev/null || true ; docker network rm deckhouse 2>/dev/null || true
		$(MAKE) registry-down
		@echo "❌ Local Docker registry has been stopped"

regenerate-menu: ## Regenerate navigation menu from API
		##~ Options: DOC_API_URL=https://example/api DOC_API_KEY=token [DOC_API_REFERER=https://deckhouse.io]
		curl --fail --retry-delay 5 -H "Referer: $${DOC_API_REFERER:-https://deckhouse.io}" --retry 5 $${DOC_API_URL:?"Please set URL for API"}?api-key=$${DOC_API_KEY:?"Please set KEY for API"}  -o /tmp/menus.json

		@jq '.header | if ( ( .en | length) < 1 ) or ( ( .ru | length) < 1 ) then error("Got empty header array!") else ( . | {"topnav": { "en": [{"items": .en}], "ru": [ {"items": .ru}  ]}}) end ' /tmp/menus.json > _data/topnav.json
		@jq '."header-products" | if ( ( .en | length) < 1 ) or ( ( .ru | length) < 1 ) then error("Got empty header array!") else . end' /tmp/menus.json > _data/topnav-l2-products.json
		@jq '.footer | if ( ( .en | length) < 1 ) or ( ( .ru | length) < 1 ) then error("Got empty footer array!") else ( . | {"columns": . }) end ' /tmp/menus.json > _data/footer.json
		@jq '.copyright | if ( ( .en | length) < 1 ) or ( ( .ru | length) < 1 ) then error("Got empty copyright array!") else . end ' /tmp/menus.json > _data/copyright.json

# Regenerate embedded modules metadata file (for local development purposes)
regenerate-metadata: werf-bin ## Regenerate embedded modules metadata file
		METADATA_SOURCE_DIR=../../ METADATA_TARGET_FILE=backends/docs-builder-template/data/dkp/embedded_modules_metadata.json ../documentation/_tools/modules_generate_metadata.sh
		$(WERF_BIN) build d8-docs-artifacts --env development --repo $(WERF_REPO)
		docker rm -f d8-docs-artifacts
		IMAGE=$$($(WERF_BIN) stage image d8-docs-artifacts --env development --repo $(WERF_REPO)) && \
		docker create --name d8-docs-artifacts $$IMAGE && \
		docker cp d8-docs-artifacts:/export/editions.json backends/docs-builder-template/data/dkp/ && \
		docker cp d8-docs-artifacts:/export/embedded_modules.json backends/docs-builder-template/data/dkp/ && \
		docker cp d8-docs-artifacts:/export/embedded_modules_metadata.json backends/docs-builder-template/data/dkp/
		docker rm -f d8-docs-artifacts

regenerate-corpus-schema: ## Regenerate the AI corpus JSON Schema embedded in corpus.json
		##~ Source of truth is the Go structs in backends/docs-builder/internal/aiexport;
		##~ this rewrites the checked-in copy the Jekyll site embeds (_data/corpus_schema.json).
		##~ Run it after changing the Corpus/Document/Chunk structs.
		cd backends/docs-builder && go test ./internal/aiexport -run TestCorpusSchema -update

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@awk 'BEGIN {\
		FS = ":.*?## "; \
	} \
	/^##@/                    { printf "\n%s\n", substr($$0, 5) } \
	/^[a-zA-Z0-9_-]+:.*?## / { printf "  %-20s %s\n", $$1, $$2 } \
	/^.?.?##~/              { printf "  %-20s %s\n", "", substr($$1, 6) }' $(MAKEFILE_LIST)

.PHONY: help up dev regenerate-menu ai-export regenerate-corpus-schema
.PHONY: werf-bin clean down regenerate-metadata registry registry-down free-port-80 external-module islandkit-snapshot
