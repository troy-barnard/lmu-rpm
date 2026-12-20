GOFLAGS_WIN := GOOS=windows GOARCH=amd64
LDFLAGS     := -trimpath -ldflags="-s -w"
CMDS        := moza-rpm lmu-dump brake-monitor

.PHONY: build test vet clean $(CMDS)

# Cross-compile every command to a Windows executable in build/ (they run under Proton).
build: $(CMDS)

$(CMDS):
	@mkdir -p build
	$(GOFLAGS_WIN) go build $(LDFLAGS) -o build/$@.exe ./cmd/$@

test:
	go test ./...

vet:
	go vet ./...
	$(GOFLAGS_WIN) go vet ./...

clean:
	rm -rf build
