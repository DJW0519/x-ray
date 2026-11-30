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

.PHONY: build test sample run report docker
