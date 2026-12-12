$(eval RELEASE_TAG := $(shell jq -r '.release_tag' component.json))
$(eval VERSION := $(shell jq -r '.version' component.json))
$(eval REGISTRY := $(shell jq -r '.registry' component.json))

.PHONY: all build release test test/coverage clean
GOVERSION ?= go
build:
	$(GOVERSION) build -v ./...
release:
	git tag -a $(RELEASE_TAG) -m "Release $(RELEASE_TAG)"
	git push origin $(RELEASE_TAG)
rm-release:
	git tag -d $(RELEASE_TAG)
	git push origin :refs/tags/$(RELEASE_TAG)
# Unit tests only: needs no Redis.
test:
	CGO_ENABLED=1 $(GOVERSION) test -v -race ./...
# Unit + integration tests with coverage (needs Redis at REDIS_ADDR, default
# localhost:6379). The shared conformance suite (pkg/client/test) and the
# samples (cmd/) are excluded: they are test and example code, not library code.
COVERAGE_MIN ?= 80
test/coverage:
	CGO_ENABLED=1 $(GOVERSION) test -race -tags=integration -covermode=atomic -coverprofile=coverage.all.txt ./...
	grep -v -E '/pkg/client/test/|/cmd/' coverage.all.txt > coverage.txt
	rm -f coverage.all.txt
	$(GOVERSION) tool cover -func=coverage.txt | tail -1
	@$(GOVERSION) tool cover -func=coverage.txt | tail -1 | awk -v min=$(COVERAGE_MIN) \
		'{ sub(/%/, "", $$NF); if ($$NF + 0 < min) { printf "coverage %s%% is below %s%%\n", $$NF, min; exit 1 } }'
test/bench:
	$(GOVERSION) mod tidy && $(GOVERSION) test -bench=. -benchmem ./...
test/bench-integration: 
	$(GOVERSION) mod tidy && $(GOVERSION) test -bench=. -benchmem --tags=integration ./...
test/integration:
	$(GOVERSION) test -v --tags=integration ./...
clean:
	rm -rf $(CURDIR)/
env_setup:
# if no docker redis is running locally, enable redis service locally
	if [ -z "$$(docker ps -q -f name=myredis)" ]; then \
		docker rm -f myredis || true; \
		docker run -d --name myredis -p 6379:6379 redis; \
	fi
