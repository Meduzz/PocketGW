BINARY := gw
IMAGE := $(BINARY):latest

.PHONY: all build docker test race fmt vet clean

all: build

build:
	go build -o $(BINARY) .

docker:
	GOOS=linux go build -o $(BINARY) .
	docker build -t $(IMAGE) .

test:
	go test ./... -count=1

race:
	go test -race ./... -count=1

fmt:
	gofmt -w .

vet:
	go vet ./...

run: build
	./$(BINARY) start

clean:
	rm -f $(BINARY)

start:
	docker run -d --name gw -p 7070:7070 gw:latest ./server start