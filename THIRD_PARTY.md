# Third-party code

## Shipped in the binary

### Redoc 2.5.4

- What: the interactive API reference served at `/docs`.
- Where: `api/viewer/redoc.standalone.js`, the file `bundles/redoc.standalone.js` from the npm
  package `redoc@2.5.4` (published 2026-09-10), unchanged. npm tarball sha1
  `c2b77b368800f56f69d43697d0fc45738fd8f466`; bundle sha256
  `dcaf76612bc4a3fbcc923a8966dee2f6146a5f32e5ce1b6f02dd60cbbf89500b`.
- Source: https://github.com/Redocly/redoc
- License: MIT, Copyright (c) 2015-present, Rebilly, Inc. Full text: `api/viewer/REDOC_LICENSE`.
- The bundle includes other open-source packages. Their notices are in
  `api/viewer/redoc.standalone.js.LICENSE.txt`, shipped with the bundle by Redoc. They are under the
  MIT license (React, classnames, Stickyfill, perfect-scrollbar, mark.js and others), except
  DOMPurify 3.4.13, which is under the Apache License 2.0 and the Mozilla Public License 2.0.

To update it, replace the three files in `api/viewer/` from a newer `redoc` release, update this
entry, and run the tests: `api/docs_test.go` checks that `/docs` serves the file in the repository.

### kin-openapi v0.152.0

- What: builds the OpenAPI description served at `/api/v0/openapi.json` when the service starts
  (`api/spec.go`, with its `openapi3gen` package). Tests also load and validate that description and
  check real responses against it.
- Source: https://github.com/getkin/kin-openapi
- License: MIT.
- It brings, also in the binary: `github.com/santhosh-tekuri/jsonschema/v6` (Apache 2.0),
  `github.com/go-openapi/jsonpointer` and `github.com/go-openapi/swag/jsonname` (Apache 2.0),
  `github.com/oasdiff/yaml` and `github.com/oasdiff/yaml3` (MIT and Apache 2.0). Tests alone use
  `github.com/gorilla/mux` (BSD 3-Clause).

### BurntSushi/toml v1.5.0

- What: reads a `permissions.toml` for the settings store that tests use (`settings/files.go`), with
  the line of a parse error.
- Source: https://github.com/BurntSushi/toml
- License: MIT, Copyright (c) 2013 TOML authors.

### golang.org/x/sys v0.50.0

- What: system calls the standard library does not offer: the terminal and socket calls of the
  command (`cmd/agentbus`); the process table on macOS (`run/`) and a turn's tag on
  its processes (`proctag/`); locked files and disk sizes (`runner/`); and the record's size
  (`store/`).
- Source: https://go.googlesource.com/sys
- License: BSD 3-Clause, Copyright 2009 The Go Authors.

### golang.org/x/text v0.44.0

- What: language tags and message text (`language`, `message`), in the binary through
  kin-openapi's `jsonschema/v6`; and case folding and one form of each accent (`cases`,
  `unicode/norm`), to tell memory files with one path apart from the rest (`homefiles/`).
- Source: https://go.googlesource.com/text
- License: BSD 3-Clause, Copyright 2009 The Go Authors.

### klauspost/compress v1.20.5

- What: decodes zstd request and reply bodies so the gateway can read them (`gateway/gateway.go`,
  `decode`). codex-cli sends its requests zstd-compressed. The record keeps pieces and the
  large fields of events compressed with it (`store/held.go`). Only `zstd` is used, which brings in
  `fse`, `huff0`, `zstd/internal/xxhash` and `internal/*`. 0.7.1 takes v1.20.5, which fixes a
  panic on crafted zstd input (GO-2026-6865, GHSA-fpmh-frq8-7rj8).
- Source: https://github.com/klauspost/compress
- License: BSD 3-Clause, Copyright (c) 2012 The Go Authors and (c) 2019 Klaus Post;
  `internal/snapref` BSD 3-Clause, Copyright (c) 2011 The Snappy-Go Authors. The module's
  `gzhttp` (Apache 2.0) and `s2/cmd` parts (MIT) are not in the binary.

### gopkg.in/yaml.v3 v3.0.1

- What: reads a package, a YAML file of the registry repository (`packages/packages.go`), into
  nodes AgentBus checks itself, so each refusal names its field. It was in `go.mod` for
  tests; 0.7.0 ships it.
- Source: https://github.com/go-yaml/yaml
- License: MIT (the parts ported from libyaml, Copyright (c) 2006-2011 Kirill Simonov) and Apache
  2.0 (the rest, Copyright 2011-2016 Canonical Ltd.).

### modelcontextprotocol/go-sdk v1.9.1

- What: the MCP client control uses to call an integration's MCP server, such as GitHub's, with the
  integration's secret (`integration/edge.go`). The official Go SDK of the Model Context Protocol.
- Source: https://github.com/modelcontextprotocol/go-sdk
- License: MIT, moving to Apache 2.0 for new contributions (its `LICENSE` says which parts are under
  which).
- It brings, also in the binary: `github.com/google/jsonschema-go` (MIT), `github.com/segmentio/encoding`
  and `github.com/segmentio/asm` (MIT), `github.com/yosida95/uritemplate/v3` (BSD 3-Clause),
  `golang.org/x/oauth2`, `golang.org/x/sync` and `golang.org/x/time` (BSD 3-Clause). Together they add
  about 1.8 MB to the stripped binary (21.7 MB to 23.5 MB, measured 2026-12-21, linux/arm64).

## Shipped beside the binary up to 0.7.8

Releases up to 0.7.8 carried a tools bundle beside the binary, in
`libexec/agentbus-tools/<bundle>`, for the box: Node.js 22.23.5 (MIT), sandbox-runtime (srt) 0.0.83
(Apache 2.0) with what it brings, and in the Linux bundles ripgrep 16.0.0 (MIT or Unlicense),
bubblewrap 0.11.0 (LGPL 2.0 or later, with libcap 2.78 and musl 1.2.5 built in) and socat 1.8.1.3
(GPL 2.0, with musl 1.2.5 built in). Each one's licence text ships inside that bundle, and that
release's `THIRD_PARTY.md` says what each holds. Since 0.8 a release carries none of them.

For each of those releases, the corresponding source of socat and bubblewrap is published as
assets of its GitHub release, beside the archives, and covered by its `checksums.txt`
(`socat-1.8.1.3.tar.gz`, `bubblewrap-0.11.0.tar.xz`), with the scripts that built the bundles
(`agentbus_<version>_tools-build.tar.gz`). Neither carries a change of ours.

Written offer: for three years after you received such a release, we will send you the complete
corresponding source of its GPL and LGPL tools, on request. Open an issue at
https://github.com/staysup/agentbus/issues naming the release.
