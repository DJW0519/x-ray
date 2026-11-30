export GOTOOLCHAIN ?= go1.25.0

build:
	go build -o exposure-xray .

test:
	go test ./...

sample: build
	./exposure-xray serve -sample

run: build
	set -a; [ -f .env ] && . ./.env; set +a; ./exposure-xray serve -addr $${XRAY_ADDR:-127.0.0.1:8096}

report: build
	set -a; [ -f .env ] && . ./.env; set +a; ./exposure-xray report

docker:
	docker build -t exposure-xray .

# Runs in Docker, reachable only from this computer. Your data stays in ./data.
docker-run: docker
	mkdir -p data
	touch .env
	docker run --rm -it -p 127.0.0.1:8096:8096 --env-file .env \
		-e XRAY_ADDR=:8096 -e XRAY_LOCAL_ONLY=1 -v "$(CURDIR)/data:/app/data" exposure-xray

.PHONY: build test sample run report docker docker-run
