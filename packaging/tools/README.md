# Packaging tools

This module only pins nfpm, which builds the deb, rpm and Arch packages, and what it needs. It's apart from the server's own module, so that none of it ends up there. To update it:

```bash
go -C packaging/tools get -tool github.com/goreleaser/nfpm/v2/cmd/nfpm@latest
```
