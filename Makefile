BINDIR ?= /usr/local/bin
BINS := pia-listregions pia-portforward pia-setup-tunnel

.PHONY: all install clean

all:
	go build -o bin/ ./cmd/...

install:
	@for bin in $(BINS); do [ -x "bin/$$bin" ] || { echo "bin/$$bin not found; run make first" >&2; exit 1; }; done
	install -d $(BINDIR)
	install -m 0755 $(addprefix bin/,$(BINS)) $(BINDIR)/

clean:
	rm -rf bin
