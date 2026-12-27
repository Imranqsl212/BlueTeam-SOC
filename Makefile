export GOCACHE := $(CURDIR)/.work/go-cache
export GOPROXY := off
export GOTOOLCHAIN := local
export npm_config_offline := true
export npm_config_cache := $(CURDIR)/.work/npm
PORT ?= 8123
OLLAMA_ORIGIN ?= http://127.0.0.1:18434
.PHONY: verify-team team team-fleet verify-team-fleet team-llm team-db team-stop demo-llm local-model model-stop verify-profiles
.PHONY: bootstrap doctor demo stop build web test verify bench package forensics-test release-check release-test release-audit candidate-sbom
bootstrap:
	GOPROXY=https://proxy.golang.org go mod download all
	npm ci --offline=false --no-audit --no-fund
doctor:
	@uname -sm && df -h . && (sysctl -n hw.memsize 2>/dev/null || grep MemTotal /proc/meminfo 2>/dev/null || echo 'RAM check unavailable')
	@go version && go env CGO_ENABLED && cc --version | head -1
	@test "$$(go env CGO_ENABLED)" = 1 || (echo 'SQLite requires CGO_ENABLED=1 and a C compiler' && exit 1)
	@node -v && npm -v
	@node -e 'const [major,minor]=process.versions.node.split(".").map(Number); if(major<22||major===22&&minor<18)throw Error("Install Node 22.18 or newer")'
	@test -x node_modules/.bin/esbuild || (echo 'Run make bootstrap first' && exit 1)
web:
	npm run build
	cp web/index.html web/dist/index.html
build: web
	go build -trimpath -o bin/bluesoc .
	go build -trimpath -o bin/soc-observe ./cmd/soc-observe
demo: build
	@mkdir -p .work
	@bin/bluesoc serve -control .work/demo.sock -port $(PORT)
demo-llm: build
	@mkdir -p .work
	@bin/bluesoc serve -control .work/demo.sock -port $(PORT) -ollama "$(OLLAMA_ORIGIN)" -model qwen2.5-coder:1.5b -model-workspace demo-third-export
local-model:
	node ops/local/model.mjs
model-stop:
	node ops/local/model.mjs stop
team: build
	node ops/team/demo.mjs
team-fleet: build
	node ops/team/demo.mjs --fleet
.PHONY: team-services-model verify-team-services-model
.PHONY: team-services team-services-stop team-services-checkpoint team-services-tools verify-team-services
team-services-tools:
	go build -trimpath -o bin/blue-inbox ./cmd/blue-inbox
team-services: build team-services-tools
	node ops/team/demo.mjs --services
team-services-model: export OLLAMA_ORIGIN := $(OLLAMA_ORIGIN)
team-services-model: build team-services-tools
	node ops/team/demo.mjs --services-model
verify-team-services-model: build team-services-tools
	@test -S .work/fleet-inference/model.sock || (echo 'Start the private model in this checkout. See docs/team-services-operations.md' && exit 1)
	BLUESOC_TEST_OLLAMA=http://127.0.0.1:18434 BLUESOC_TEST_MODEL=qwen2.5-coder:1.5b node --test tests/teamdemo/services-model.mjs
team-services-stop:
	@node ops/team/demo.mjs --services-stop
team-services-checkpoint:
	@node ops/team/demo.mjs --services-checkpoint
verify-team-services: build team-services-tools
	node --test --test-concurrency=1 ops/team/services.test.mjs tests/teamdemo/services.test.mjs tests/teamdemo/services-owner.mjs tests/teamdemo/services-handoff.mjs tests/teamdemo/services-api.mjs tests/teamdemo/services-edge.mjs
verify-team-fleet: fleet-lab-build
	node tests/browser/team-fleet.mjs
.PHONY: verify-fleet-recovery
verify-fleet-recovery: build
	@test ! -L .work
	@mkdir -p .work
	go build -trimpath -o .work/fleet-recovery ./tests/fleetlab/recovery
	node tests/browser/fleet-recovery.mjs bin/bluesoc .work/fleet-recovery
.PHONY: verify-team-installer
verify-team-installer: fleet-lab-build
	@test -n "$$ARCHIVE" && test -n "$$SHA256" || (echo 'Supply ARCHIVE and its independently trusted SHA256'; exit 1)
	python3 -I -B ops/agent/verify_linux.py "$$ARCHIVE" "$$SHA256" --exercise
team-llm: build
	TEAM_OLLAMA="$(OLLAMA_ORIGIN)" node ops/team/demo.mjs
team-db:
	node ops/team/demo.mjs --db-only
team-stop:
	@bin/bluesoc stop -control "$${BLUE_TEAM_ROOT:-.data/team}/app.sock"
stop:
	@bin/bluesoc stop -control .work/demo.sock
test: web
	go test -p 2 ./...
	node --test web/src/*.test.mjs web/src/*/*.test.mjs
	node --test ops/local/fixture-model.test.mjs tests/fleetlab/*.test.mjs
	node --test tests/community/*.test.mjs
	node --test tests/protection/*.test.mjs tests/serviceinput/*.test.mjs
package: build
	node ops/local/package.mjs
.PHONY: package-offline
package-offline: build
	node ops/install/offline.mjs
release-check:
	go run ./cmd/release-check -file docs/release-gates.json -root . -max-age 168h
release-test:
	python3 -I -B tests/windows/test_package.py
	python3 -I -B tests/serviceinput/test_package.py
	python3 -I -B tests/servicevps/test_vps_package.py
	python3 -I -B tests/ruleskit/test_package.py
	python3 -I -B tests/ruleskit/test_trial.py
	python3 -I -B tests/ruleskit/test_assembly.py
	python3 -I -B tests/ruleskit/test_delivery.py
	node --test tests/rules/guide-content.test.mjs tests/rules/offline-guide.test.mjs
	python3 -I -B tests/protection/test_kit.py
	python3 -I -B ops/protection/gateway/linux/test_kit.py
	python3 -I -B ops/agent/test_archive.py
	python3 -I -B ops/agent/test_verify_linux.py
	node --test tests/release/gate-evidence.test.mjs ops/local/candidate-sbom.test.mjs ops/local/package.test.mjs ops/local/release-preview.test.mjs ops/local/sbom.test.mjs tests/release/release-check.mjs tests/release/public-docs.mjs tests/release/sbom.mjs
	node tests/release/docs-links.mjs
	node tests/release/licenses.mjs --self-test
	node tests/release/support-matrix.mjs --self-test
	node tests/release/status-contract.mjs --self-test
candidate-sbom:
	@test ! -L .work
	@mkdir -p .work/evidence
	@test ! -L .work/evidence
	@chmod 700 .work/evidence
	sh ops/linux/source.sh
	node ops/local/candidate-sbom.mjs --archive release/blue-soc-source.tar.gz --output .work/evidence/sbom.spdx.json
release-audit: release-test
	node tests/release/source-archive.mjs
	$(MAKE) candidate-sbom
	node tests/release/hygiene.mjs
	$(MAKE) release-check
forensics-test:
	.work/forensics/bin/python -I -B -m unittest discover -s ops/evtx
	.work/forensics/bin/python -I -B -m unittest discover -s ops/artifacts
verify: doctor test $(if $(filter 1,$(CORE_ONLY)),build,package)
	@test -z "$$(gofmt -l *.go cmd internal tests ops docs/contributing)" || (gofmt -l *.go cmd internal tests ops docs/contributing && exit 1)
	go mod verify
	go vet ./...
	node_modules/.bin/prettier --check web/src web/index.html tsconfig.json ops/local/*.mjs ops/team/*.mjs tests/browser/*.mjs tests/release/*.mjs tests/teamdemo/*.mjs docs/openapi.yaml docs/openapi-services.yaml docs/support-matrix.json
	npm run typecheck
ifneq ($(CORE_ONLY),1)
	$(MAKE) release-test
endif
	@if [ -x .work/forensics/bin/python ]; then $(MAKE) forensics-test; else echo 'SKIP optional EVTX and YARA Python tests (install ops/requirements.txt in .work/forensics)'; fi
	@if [ -z "$$BLUESOC_TEST_POSTGRES" ]; then echo 'SKIP PostgreSQL integration tests (see docs/team.md)'; fi
	@if [ -z "$$BLUESOC_TEST_OLLAMA" ]; then echo 'SKIP live model evaluation (see docs/local-model.md)'; fi
	node --test ops/team/*.test.mjs
ifneq ($(CORE_ONLY),1)
	node ops/local/smoke.mjs
endif
	npm run browser
	node tests/browser/static-demo.mjs
	node tests/browser/services.mjs
	node tests/rules/check.mjs bin/bluesoc
	node --test tests/rules/ci.test.mjs
	node tests/browser/impact.mjs
	node tests/browser/daily-service.mjs
	node tests/browser/daily-delivery.mjs
	node tests/browser/impact-owner.mjs
	node tests/browser/impact-routes.mjs
	@case "$$(uname -s)" in Darwin|Linux) node tests/serviceinput/verify-exports.mjs bin/bluesoc && node tests/serviceinput/verify-pair.mjs bin/bluesoc ;; *) echo 'SKIP optional POSIX export and pairing CLI checks' ;; esac
verify-team:
	sh ops/team/check.sh
.PHONY: verify-team-hundred verify-team-hundred-soak
verify-team-hundred-soak: build
	node tests/teamdemo/hundred.mjs --ten-minutes
verify-team-hundred: build
	node tests/teamdemo/hundred.mjs
verify-profiles: build
	@test -n "$$BLUESOC_TEST_POSTGRES" && test -n "$$BLUESOC_TEST_OLLAMA" && test -n "$$BLUESOC_TEST_MODEL" || (echo 'See docs/team.md for the private test cluster and installed model settings' && exit 1)
	go test -race -p 2 -count=1 -v . ./internal/team ./internal/localmodel ./internal/app ./tests/teamapi
	go test -count=1 -v ./tests/evaluation
	node --test ops/team/*.test.mjs
bench:
	go run ./tests/perf

.PHONY: agent fleet-lab-build
agent:
	go build -trimpath -o bin/bluesoc-agent ./cmd/bluesoc-agent
	cargo build --manifest-path endpoint/Cargo.toml --locked --offline
	cp endpoint/target/debug/bluesoc-endpoint bin/
fleet-lab-build: build
	mkdir -p .work/fleet-lab
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o .work/fleet-lab/bluesoc-agent ./cmd/bluesoc-agent
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o .work/fleet-lab/lab-loopback ./tests/fleetlab

.PHONY: agent-platform team-load-plan team-load-probe team-load-network team-load-soak team-load-devices
ifeq ($(strip $(TEAMLOAD_DRIVER)),)
TEAMLOAD_RUN = go run -p 2 -tags capacity -trimpath ./tests/teamload
else
TEAMLOAD_RUN = "$(TEAMLOAD_DRIVER)"
define teamload-check-driver
	@case "$(TEAMLOAD_DRIVER)" in /*) ;; *) echo 'TEAMLOAD_DRIVER must be an absolute path'; exit 1;; esac
	@test -n "$$BLUE_SOC_TEAMLOAD_DRIVER_SHA256" || (echo 'Set BLUE_SOC_TEAMLOAD_DRIVER_SHA256 to the verified driver digest'; exit 1)
endef
endif
agent-platform:
	@test -n "$(TARGET)" && test -n "$(OUT)" || (echo 'Set TARGET=os-arch and OUT=new-directory'; exit 1)
	node ops/agent/platform.mjs "$(TARGET)" "$(OUT)" $(if $(filter 1,$(NATIVE)),--smoke)
team-load-plan:
	go run ./tests/teamload -plan=team
team-load-probe:
	$(teamload-check-driver)
	BLUE_SOC_TEAMLOAD_ALLOW=team_probe BLUE_SOC_TEAMLOAD_SECONDS=60 $(TEAMLOAD_RUN) -profile=team_probe -execute
team-load-network:
	$(teamload-check-driver)
	BLUE_SOC_TEAMLOAD_ALLOW=team_network BLUE_SOC_TEAMLOAD_SECONDS=600 $(TEAMLOAD_RUN) -profile=team_network -execute
team-load-soak:
	$(teamload-check-driver)
	BLUE_SOC_TEAMLOAD_ALLOW=team_soak BLUE_SOC_TEAMLOAD_SECONDS=3600 $(TEAMLOAD_RUN) -profile=team_soak -execute
team-load-devices:
	@test "$(DEVICES)" = 100 || test "$(DEVICES)" = 1000 || test "$(DEVICES)" = 10000 || (echo 'Set DEVICES to 100, 1000 or 10000'; exit 1)
	BLUE_SOC_TEAMLOAD_ALLOW="$(DEVICES)" go run -tags capacity ./tests/teamload -devices="$(DEVICES)" -execute

.PHONY: protection-build protection-lab protection-lab-stop verify-protection verify-protection-full verify-protection-node verify-protection-mixed verify-protection-decisions
.PHONY: verify-protection-file verify-protection-readiness verify-protection-retry verify-protection-withdraw verify-protection-volume verify-protection-edge-volume protection-film
protection-build: web
	sh ops/protection/build.sh
protection-lab: protection-build
	@node ops/protection/lab.mjs $(if $(filter 1,$(TEAM)),team,lite)
protection-lab-stop:
	@node ops/protection/lab.mjs stop
protection-film: protection-build
	node tests/protection/record.mjs
verify-protection: protection-build
	node tests/protection/verify.mjs
verify-protection-full: protection-build
	node tests/protection/verify.mjs --full
verify-protection-node:
	@test -n "$$ARCHIVE" && test -n "$$SHA256" && test -n "$$PREVIOUS_SETUP" && test -n "$$PREVIOUS_SHA256" && test -n "$$ZIG" || (echo 'See docs/service-input-build.md for the Linux node kit, earlier setup and local Zig toolchain.' && exit 1)
	python3 -I -B tests/serviceinput/verify-agent.py "$$ARCHIVE" "$$SHA256" --previous-setup "$$PREVIOUS_SETUP" --previous-sha256 "$$PREVIOUS_SHA256" --zig "$$ZIG" $(if $(filter 1,$(TRANSLATED)),--allow-translation)
verify-protection-mixed: protection-build
	node tests/protection/mixed.mjs
verify-protection-decisions: protection-build
	node tests/protection/decisions.mjs
verify-protection-retry: protection-build
	node tests/protection/notify-retry.mjs
verify-protection-withdraw: protection-build
	node tests/protection/withdraw.mjs
verify-protection-file: web
	go test -p 1 -count=1 -tags=servicebrowser -run '^TestServiceFileBrowser$$' -v ./internal/app
verify-protection-readiness: protection-build
	node tests/protection/readiness.mjs
verify-protection-edge-volume:
	GOMAXPROCS=1 go test -p 1 -count=1 -tags=servicevolume -timeout=5m -run '^TestServiceEdgeVolumeAtRowLimit$$' -v ./internal/app

verify-protection-volume:
	go test -p 1 -count=1 -tags=servicevolume -run '^TestServiceVolumeAtRowLimit$$' -v ./internal/app
