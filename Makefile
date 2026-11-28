# Ink Alibi — build, test and ship.
SHELL := /bin/bash
VERSION := $(shell cat VERSION)

.PHONY: web test build run image deploy dev dev-server dev-web

web:
	cd web && npm ci --no-audit --no-fund && npm run build

test:
	cd server && go vet ./... && go test -race -count=1 ./...
	cd web && npx tsc --noEmit

build: web
	cd server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION)" -o bin/inkalibi .

# Build the production binary and run it locally on http://localhost:8080
# (data, incl. the admin setup code, goes to server/data).
run: build
	cd server && DEV=1 DATA_DIR=./data CLIENT_IP_HEADER=X-Real-IP ./bin/inkalibi

image: build
	docker build -q -t inkalibi:$(VERSION)-$$(date -u +%Y%m%d-%H%M) .

deploy:
	scripts/deploy.sh

dev:
	@trap 'kill 0' EXIT INT TERM; \
	( cd server && DEV=1 DATA_DIR=./data go run . ) & \
	( cd web && npm run dev ) & \
	wait

dev-server:
	cd server && DEV=1 DATA_DIR=./data go run .

dev-web:
	cd web && npm run dev
