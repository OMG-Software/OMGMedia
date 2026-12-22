# Packaging tools

This module only pins nfpm, which builds the deb, rpm and Arch packages, govulncheck, which looks for known vulnerabilities, and what they need. It's apart from the server's own module, so that none of it ends up there. To update them:

```bash
go -C packaging/tools get -tool github.com/goreleaser/nfpm/v2/cmd/nfpm@latest
go -C packaging/tools get -tool golang.org/x/vuln/cmd/govulncheck@latest
```
