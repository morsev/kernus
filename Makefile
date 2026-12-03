.PHONY: build run run-daemon run-mock test vet lint clean docker-build test-containers clean-test-containers

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o kernus .

run:
	go run . see

run-daemon:
	go run . run -c kernus.yaml

run-mock:
	go run . run --mock

test:
	go test ./... -v -race

vet:
	go vet ./...

lint:
	golangci-lint run ./...

docker-build:
	docker build -t kernus:local .

clean:
	rm -f kernus kernus.exe

test-containers:
	@echo "Creating test containers with known exit codes..."
	@docker rm -f kernus-test-clean kernus-test-crash kernus-test-killed 2>/dev/null; true
	@docker run --name kernus-test-clean alpine sh -c "exit 0"
	@docker run --name kernus-test-crash alpine sh -c "exit 1"
	@docker run --name kernus-test-killed alpine sh -c "exit 137"
	@echo "✓ Created: kernus-test-clean (exit 0 / clean_stop)"
	@echo "✓ Created: kernus-test-crash (exit 1 / app_crashed)"
	@echo "✓ Created: kernus-test-killed (exit 137 / force_killed)"
	@echo "  Run 'kernus run' to inspect and test alerts locally."

clean-test-containers:
	@docker rm -f kernus-test-clean kernus-test-crash kernus-test-killed 2>/dev/null; true
	@echo "✓ Test containers removed."
