.PHONY: test vet icons dev release clean

test:
	CGO_ENABLED=0 go test ./...

vet:
	go tool mygo vet .

icons:
	go run scripts/gen_icons.go

dev:
	CGO_ENABLED=0 go tool mygo dev

release: icons
	bash scripts/release.sh

clean:
	rm -rf build
