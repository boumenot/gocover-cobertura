## Forked from t-yuki

This is a **fork** of https://github.com/boumenot/gocover-cobertura.

At the time of this writing the repository appears to be on *pause* with
several outstanding PRs, and forks with interesting contributions.  This
repo consolidates those outstanding forks, and combines them into one repo.

\[**2026-05-01**\]: This project has evolved from a private fork
created for my own needs into something that is now used by many
others. Historically, I have not focused heavily on maintaining this
repository—I’ve occasionally merged PRs or made fixes, but for my
purposes, the functionality was “good enough.”

However, that context has changed. While this fork met my original
goals, it is now clear that others are relying on it. As a result, I
feel a greater sense of responsibility for its quality and stability.

To address this, I plan to strengthen the repository by introducing a
regression test suite based on popular open-source Go projects. The
current test coverage is minimal and needs improvement. Although
several PRs have identified issues, the lack of comprehensive testing
makes it difficult to confidently ensure that new changes do not
introduce regressions.

The goal of the regression suite is to lock in current behavior and
enable more deliberate, explicit decisions when making changes. I also
hope to extract simplified reproductions from identified issues, which
should help improve long-term maintainability (AI has been especially
helpful in this area).

I don’t expect to spend much more time here, but I will be more
intentional about stewardship now that others depend on it.

go tool cover XML (Cobertura) export
====================================

This is a simple helper tool for generating XML output in [Cobertura](http://cobertura.sourceforge.net/) format
for CIs like [Jenkins](https://wiki.jenkins-ci.org/display/JENKINS/Cobertura+Plugin) and others
from [go tool cover](https://code.google.com/p/go.tools/) output.

Installation
------------

Requires Go 1.26.0 or later. CI tests the latest patch releases of Go 1.26
and Go 1.27.

Just type the following to install the program and its dependencies:

    $ go get github.com/boumenot/gocover-cobertura

### Release builds

Build release binaries with the latest stable Go release, currently Go 1.27.5,
while keeping the minimum supported version at Go 1.26:

    $ GOTOOLCHAIN=go1.27.5 go build .

Usage
-----

`gocover-cobertura` reads from the standard input:

    $ go test -coverprofile=coverage.txt -covermode count github.com/gorilla/mux
    $ gocover-cobertura < coverage.txt > coverage.xml

Note that you should run this from the directory which holds your `go.mod` file.

Malformed coverage records are fatal with or without `-strict`: conversion
exits nonzero without emitting XML, and the error includes the 1-based input
line number and offending record. This includes truncated records, invalid
numeric fields, and numbers outside the supported integer range, even in
ignored files. Empty or whitespace-only lines after the mode header are
ignored; a blank line before the header is invalid. A final valid record
does not need a trailing newline. These parse errors are distinct from
unresolved-package warnings, which remain skips controlled by `-strict`.

**Windows note:** PowerShell does not support the `<` operator for stdin
redirection.  Use piping instead:

    Get-Content coverage.txt | gocover-cobertura > coverage.xml

In `cmd.exe`, `<` works but may cause encoding issues with non-ASCII file
paths.  The piping approach above avoids this problem on both shells.

### Flags

Some flags can be passed (each flag should only be used once):

- `-by-files`

  Code coverage is organized by class by default.  This flag organizes code
  coverage by the name of the file, which the same behavior as `go tool cover`.

- `-ignore-dirs PATTERN`

  ignore directories matching `PATTERN` regular expression. Full
  directory names are matched, as
  `github.com/boumenot/gocover-cobertura` (and so `github.com/boumenot`
  and `github.com`), examples of use:
  ```
  # A specific directory
  -ignore-dirs '^github\.com/boumenot/gocover-cobertura/testdata$'
  # All directories autogen and any of their subdirs
  -ignore-dirs '/autogen$'
  ```

- `-ignore-files PATTERN`

  ignore files matching `PATTERN` regular expression. Full file names
  are matched, as `github.com/boumenot/gocover-cobertura/profile.go`,
  examples of use:
  ```
  # A specific file
  -ignore-files '^github\.com/boumenot/gocover-cobertura/profile\.go$'
  # All files ending with _gen.go
  -ignore-files '_gen\.go$'
  # All files in a directory autogen (or any of its subdirs)
  -ignore-files '/autogen/'
  ```

- `-ignore-gen-files`

  ignore generated files. Typically files containing a comment
  indicating that the file has been automatically generated. See
  `genCodeRe` regexp in [ignore.go](ignore.go).

  Ignore matching always uses the full filename from the coverage profile,
  including the module path, with Windows separators normalized to `/`.
  This applies before and after reading source contents; module-relative
  filenames in the XML output do not change regex matching. Generated-file
  decisions are cached separately for each full profile filename.

- `-ignore-non-code-lines`

  ignore lines with no code. The coverage report generated by
  `go tool cover` includes some lines with no code. This flag
  strips lines with no code from coverage data.

- `-path DIR`

  set the project directory for package resolution.  By default,
  `gocover-cobertura` resolves packages relative to the current working
  directory.  Use this flag when running from a different directory than
  the module root, for example in monorepos with nested modules:

      gocover-cobertura -path /repo/services/api < coverage.txt > coverage.xml

- `-strict`

  exit with an error if any profiles are skipped due to missing package,
  module, or source-file information. By default, skipped profiles produce warnings
  on stderr but the tool exits successfully.  Use this flag in CI
  pipelines to catch silent data loss:

      gocover-cobertura -strict < coverage.txt > coverage.xml

### Build tags

If your tests use [build tags](https://pkg.go.dev/cmd/go#hdr-Build_constraints),
you must pass the same tags when running `gocover-cobertura`.  The tool uses
[`packages.Load`](https://pkg.go.dev/golang.org/x/tools/go/packages#Load) to
resolve source files, and it needs matching tags to find the right files.

Pass tags via the
[`GOFLAGS`](https://pkg.go.dev/cmd/go#hdr-Environment_variables) environment
variable:

    # Single tag
    GOFLAGS="-tags=integration" gocover-cobertura < coverage.txt > coverage.xml

    # Multiple tags
    GOFLAGS="-tags=integration,e2e" gocover-cobertura < coverage.txt > coverage.xml

On Windows (PowerShell):

    $env:GOFLAGS="-tags=integration"; gocover-cobertura < coverage.txt > coverage.xml

**Why is this needed?**  When you run `go test -tags=integration -coverprofile=coverage.txt`,
the coverage profile includes files that are only compiled with that tag (e.g. files
with `//go:build integration`).  Without the matching tag, `gocover-cobertura` cannot
locate those files and will skip them with a warning on stderr.

Troubleshooting
---------------

### Warning: skipping profile — no package/module information available

This warning means `gocover-cobertura` could not resolve a package from the
coverage profile.  Common causes:

- **Missing build tags** — see [Build tags](#build-tags) above.
- **Wrong working directory** — run from the directory containing `go.mod`,
  or use the `-path` flag.
- **Standard library packages** — coverage profiles occasionally include
  stdlib packages, which have no module info.  These are safely skipped.

### Warning: skipping profile — unable to determine file path

The package was resolved but a specific source file was not found.  This
typically happens when the coverage profile was generated on a different
platform (e.g. `_windows.go` files in a profile generated on Windows, but
the converter is running on Linux).  These files are safely skipped.
Default conversion preserves the remaining coverage; `-strict` rejects the
incomplete report. Matching `GOFLAGS` build tags and `GOOS`/`GOARCH` to the
profile's build environment makes excluded files available. Source files that
are found but cannot be read or parsed remain fatal errors in both modes.

### Package-level closures

Package-level function literals are included even when nested in initializer
calls, conversions, or composite literals. Nested closures within a function
are counted with the enclosing function, not as additional methods.

### Shared source lines

Each class emits a physical source line once, even when multiple methods share
it. Class and report totals use these unique class lines, while method details
retain their own coverage. In `set` mode a shared line is covered if any of its
blocks ran; `count` and `atomic` modes sum each contributing profile block once
per class. The same applies with `-by-files`; lines from different files remain
separate.

### Branch coverage is always 0

The Cobertura format supports branch coverage (`branch-rate`, `branch="true"`
on lines), but `gocover-cobertura` always reports `branch-rate="0"`.

Go's [coverage instrumentation](https://go.dev/blog/cover) tracks which
statement blocks were executed, not which branch paths were taken.  While
branch points (if/else, switch) can sometimes be *inferred* from block
boundaries, Go does not produce enough structural information to reliably
count the number of branch arms at a decision point.  Reporting inaccurate
branch coverage would be worse than reporting none, so this tool leaves
branch-rate at 0.

### Line coverage with no measured lines

Methods, classes, packages, and reports with no measured lines have
`line-rate="0"`, not an undefined or perfect rate. This includes header-only
profiles and profiles whose files are all filtered out. Empty reports retain
`lines-valid="0"` and `lines-covered="0"`; no covered lines are invented.
Nonempty rates remain the fraction of measured lines with hits.

Regression Tests
----------------

A snapshot-based regression test suite verifies that conversion output remains
stable across code changes.  The suite converts real coverage profiles from
open-source Go projects and compares the XML output against checked-in golden
files.  Each regression fixture validates the default output against
`golden.xml` and the `-ignore-non-code-lines` output against
`golden-ignore-non-code-lines.xml`.

**Running regression tests** (Linux only):

    go test -tags regression -run TestRegression -v -timeout 600s

**Updating golden files** after intentional changes:

    go test -tags regression -run TestRegression -update -v -timeout 600s
    git diff testdata/regression/  # review the changes

**Platform note:** Golden files are generated on Linux.  The regression tests
are skipped on non-Linux platforms because coverage profiles may reference
platform-specific source files (e.g. `_windows.go`) that are unavailable on
other operating systems.  To regenerate golden files on Windows, use WSL.

**Current corpus:**

| Project | Tag | Lines |
|---------|-----|-------|
| gorilla/mux | v1.8.1 | 946 |
| spf13/cobra | v1.8.1 | 4,420 |
| approvals/go-approval-tests | v1.9.1 | 1,785 |
| junegunn/fzf | v0.60.0 | 14,137 |
| stretchr/testify | v1.10.0 | 3,196 |
| prometheus/prometheus | v3.2.0 | 78,123 |
| kubernetes/kubernetes | v1.32.0 | 26,956 |

~~Authors~~Merger
-------

[Christopher Boumenot (boumenot)](https://github.com/boumenot)

Thanks
------

 * [Yukinari Toyota (t-yuki)](https://github.com/t-yuki)
 * This tool is originated from [gocov-xml](https://github.com/AlekSi/gocov-xml) by [Alexey Palazhchenko (AlekSi)](https://github.com/AlekSi)
 * [DarcySail](https://github.com/DarcySail)'s [PR](https://github.com/t-yuki/gocover-cobertura/pull/22)
 * [maxatome](https://github.com/maxatome)'s [PR](https://github.com/t-yuki/gocover-cobertura/pull/19)
 * [elliotmr](https://github.com/elliotmr)'s [branch](https://github.com/elliotmr/gocover-cobertura)
