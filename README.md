# replacedrift: find go.mod replace directives that hold dependencies back

[![CI](https://github.com/GillMacedo/replacedrift/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/replacedrift/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for Go teams that keep `replace` and `exclude` directives in go.mod. It compares each directive with the module graph the go command really builds, and reports replaces that keep a dependency older than other modules require, version-specific replaces that stopped applying after an upgrade, and directives that do nothing.**

A `replace` in go.mod wins over every `require` in the module graph, and Go prints no warning when it does. A replace added during an incident stays after the reason is gone. When a dependency later starts to need a newer version, or Dependabot or Renovate raises the require line, the build keeps the old code, and `go build`, `go mod tidy` and `go list` all succeed. A replace that names one version (`replace M v1.2.0 => ...`) silently stops applying once M is upgraded, so the fork or fix it carried is gone from the build.

`replacedrift` runs `go mod edit -json`, `go list -m -json all` and `go mod graph` read-only, and for each directive says what the build does with it, which modules require a newer version, and the go.mod line. If the go command fails, or a saved snapshot is cut off or edited, it says so and exits 3 instead of reporting that all is well.

## What you can ask Claude

- "Dependabot bumped this dependency but our binary still has the old version. Why?"
- "Which of the replace directives in our go.mod still matter?"
- "Review this go.mod change. Does any replace hold something back?"
- "Clean up the replace block in each module of this monorepo."

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/replacedrift
    claude plugin install replacedrift@replacedrift-marketplace

Or as a CLI with Go 1.22 or newer. It has no dependencies:

    go run github.com/GillMacedo/replacedrift/plugin/scripts@v0.1.0 path/to/module

From a clone, use `go run ./plugin/scripts`, or `sh plugin/scripts/run.sh` from any folder.

## Example

`examples/shop` is a made-up module. It requires `example.com/b`, which needs `example.com/lib v1.5.0` for correct rounding and says so in its go.mod. The shop's go.mod still has a replace that pins `lib` to v1.2.0. `examples/snapshots/shop` holds the go command's output for it, saved with `-save`, so this runs offline from a clone:

    $ go run ./plugin/scripts -load examples/snapshots/shop
    example.com/shop (examples/snapshots/shop): 3 replaces, 0 excludes. 2 problems, 1 note.

    HELD-BACK  replace example.com/lib => example.com/lib v1.2.0  (go.mod:11)
      The build uses v1.2.0, but the module graph selects v1.5.0. A dependency
      requires a newer version and gets older code than it declared, with no
      warning from Go.
        example.com/shop (this module's go.mod) requires v1.5.0
        example.com/b@v1.0.0 requires v1.5.0

    NOT-APPLIED  replace example.com/b v0.9.0 => example.com/b v1.0.0  (go.mod:14)
      This only replaces example.com/b v0.9.0, and the build selects v1.0.0, so
      the replacement isn't used. If it carried a fix or a fork, the build has
      lost it, probably since example.com/b was upgraded.

    UNUSED: the replaced module isn't in the build list, so these do nothing
      replace example.com/gone => ../gone  (go.mod:17)

The program really runs the old code: built with that go.mod it prints `lib v1.2.0, total of 0.29 and 0.57: 84 cents`, and without the replace it prints `86 cents`. The integration tests build and run both versions to check this.

### Real projects

The other snapshots come from open-source projects on 2026-12-07 (see `examples/README.md`). Cortex pins `github.com/ionos-cloud/sdk-go/v6` to v6.0.4 with the comment "the v6.0.5851 Prometheus depends on doesn't seem to exist anymore?". The Prometheus version Cortex uses now requires v6.3.5, which exists on the Go module proxy:

    $ go run ./plugin/scripts -load examples/snapshots/cortex
    github.com/cortexproject/cortex (examples/snapshots/cortex): 9 replaces, 1 exclude. 1 problem, 9 notes.

    HELD-BACK  replace github.com/ionos-cloud/sdk-go/v6 => github.com/ionos-cloud/sdk-go/v6 v6.0.4  (go.mod:348)
      The build uses v6.0.4, but the module graph selects v6.3.5. A dependency
      requires a newer version and gets older code than it declared, with no
      warning from Go.
        github.com/prometheus/prometheus@v0.309.1 requires v6.3.5

    UNUSED: the replaced module isn't in the build list, so these do nothing
      replace git.apache.org/thrift.git => github.com/apache/thrift v0.0.0-20180902110319-2566ecd5d999  (go.mod:336)
      replace github.com/google/gnostic => github.com/googleapis/gnostic v0.6.9  (go.mod:350)

    FORK: another module path replaces every version, so check that it has the changes up to the selected version
      replace github.com/weaveworks/common => github.com/cortexproject/weaveworks-common v0.0.0-20260508185357-75366cf4edfb, graph selects v0.0.0-20230728070032-dd9e68f319d5  (go.mod:333)
      replace github.com/gocql/gocql => github.com/grafana/gocql v0.0.0-20200605141915-ba5dc39ece85, graph selects v0.0.0-20210515062232-b7ef815b4556  (go.mod:339)
      replace github.com/hashicorp/memberlist => github.com/grafana/memberlist v0.3.1-0.20220714140823-09ffed8adbbe, graph selects v0.6.0  (go.mod:342)
      replace github.com/vimeo/galaxycache => github.com/thanos-community/galaxycache v0.0.0-20211122094458-3a32041a1f1e, graph selects v1.3.1  (go.mod:345)
      replace gopkg.in/alecthomas/kingpin.v2 => github.com/alecthomas/kingpin v1.3.8-0.20210301060133-17f40c25f497, graph selects v2.2.6  (go.mod:354)

    PINNED: the replacement is the version the graph selects anyway. A dependency that later needs a newer one will be held back
      replace github.com/prometheus/otlptranslator => github.com/prometheus/otlptranslator v1.0.0  (go.mod:360)

    EXCLUDE-UNUSED: nothing in the graph requires the excluded version, so these do nothing
      exclude github.com/envoyproxy/go-control-plane/envoy v1.32.3, graph selects v1.37.0  (go.mod:357)

Whether the pin is still needed is for the maintainers to judge. The tool shows that the situation the comment describes has changed. Thanos pins capnp on purpose, with a comment that links its issue 7944, while its own require line asks for a newer version:

    $ go run ./plugin/scripts -load examples/snapshots/thanos
    github.com/thanos-io/thanos (examples/snapshots/thanos): 6 replaces, 0 excludes. 1 problem, 5 notes.

    HELD-BACK  replace capnproto.org/go/capnp/v3 => capnproto.org/go/capnp/v3 v3.0.0-alpha.30  (go.mod:331)
      The build uses v3.0.0-alpha.30, but the module graph selects v3.1.0-alpha.1.
      Only this module's own require line asks for the newer version, maybe raised
      by an update tool, and the replace overrides it without a warning.
        github.com/thanos-io/thanos (this module's go.mod) requires v3.1.0-alpha.1

    FORK: another module path replaces every version, so check that it has the changes up to the selected version
      replace github.com/bradfitz/gomemcache => github.com/themihai/gomemcache v0.0.0-20180902122335-24332e2d58ab, graph selects v0.0.0-20250403215159-8d39553ac7cf  (go.mod:335)
      replace github.com/sercand/kuberesolver/v4 => github.com/sercand/kuberesolver/v5 v5.1.1, graph selects v4.0.0  (go.mod:338)
      replace github.com/vimeo/galaxycache => github.com/thanos-community/galaxycache v0.0.0-20211122094458-3a32041a1f1e, graph selects v1.3.1  (go.mod:340)
      replace gopkg.in/alecthomas/kingpin.v2 => github.com/alecthomas/kingpin v1.3.8-0.20210301060133-17f40c25f497, graph selects v2.2.6  (go.mod:343)
      replace zenhack.net/go/util => github.com/zenhack/go-util v0.0.0-20231005031245-66f5419c2aea, graph selects v0.0.0-20230414204917-531d38494cf5  (go.mod:346)

A module whose replaces are all in order stays quiet, and `-fail` exits 0:

    $ go run ./plugin/scripts -fail -load examples/snapshots/cilium
    github.com/cilium/cilium (examples/snapshots/cilium): 1 replace, 0 excludes. No replace is held back or unapplied. 1 note.

    FORK: another module path replaces every version, so check that it has the changes up to the selected version
      replace sigs.k8s.io/controller-tools => github.com/cilium/controller-tools v0.22.0-1, graph selects v0.21.0  (go.mod:340)

A snapshot whose `go mod graph` output lost its last line still parses. `-save` records each file's SHA-256, so `-load` catches it and gives no result. `go run` turns every failing exit code into 1, so this uses `run.sh` to show the real one:

    $ sh plugin/scripts/run.sh -load examples/snapshots/shop-cut; echo "exit $?"
    examples/snapshots/shop-cut: CAN'T CHECK. The input can't be trusted, so there is no result:
      - graph.txt in the snapshot examples/snapshots/shop-cut changed after it was saved (its SHA-256 doesn't match snapshot.json), so it may be cut off or edited
    exit 3

## Usage

    replacedrift [-fail] [-json] [-r] [-save DIR] [MODULE_DIR ...]
    replacedrift [-fail] [-json] -load SNAPSHOT_DIR

- With no directory it checks the module in the current directory. `-r` checks every module below each directory, skipping `vendor`, `testdata` and hidden folders, for repositories with several go.mod files.
- It runs the go commands with `GOWORK=off` and `GOFLAGS=-mod=readonly`, so it reads each module on its own, as CI and the people who import it see it, and never changes go.mod or go.sum. `go list -m all` needs the go.mod files of every dependency. It downloads them through your `GOPROXY` the first time, or uses the module cache.
- `-save DIR` writes the three outputs, a copy of go.mod and a `snapshot.json` with their SHA-256 sums. `-load DIR` checks a saved snapshot without running go, for example in a later CI job or on a machine without the module cache.
- `-fail` exits 1 when a replace is held back or not applied. Notes never fail the run.
- `-json` prints every finding with its message, the selected version, what the build uses and the requiring modules. Problematic replacements include an optional `Comment` field for adjacent `//` lines above the directive.
- Exit code 2 means bad usage or a directory that doesn't exist. **Exit code 3 means a module or snapshot can't be trusted**, with or without `-fail`: a go command failed (go.mod doesn't parse, a go.sum entry is missing, a download failed), an output is empty, binary or cut off, the three outputs don't agree with each other, or a snapshot file doesn't match its SHA-256. It prints why and no result. With `-r`, one such module makes the whole run exit 3.

## What it reports

| Kind | Meaning | Counts for `-fail` |
|---|---|---|
| held-back | The replacement is the same module at a lower version than the graph selects. Lists each module that requires more | yes |
| not-applied | A version-specific replace names a version the build doesn't select, or a version-specific one overrides this one | yes |
| unused | The replaced module isn't in the build list | no |
| incompatible | One side is a `+incompatible` tag, which Go ranks by number, so `v12.0.0+incompatible` beats `v0.37.3` even when it is older | no |
| fork | Another module path replaces every version, so versions can't be compared | no |
| pinned | The replacement equals the selected version, so it does nothing today and will hold back a later upgrade | no |
| ahead | The replacement is newer than the graph selects. Raising the require line does the same | no |
| local | A directory replaces the module. Importers don't get it, and `go install module@version` refuses modules with replaces | no |
| exclude-active | A module requires the excluded version, so Go uses the next one | no |
| exclude-unused | Nothing requires the excluded version | no |

"Selected" is the `Version` that `go list -m -json all` reports, which is the version minimal version selection picks before the replacement is applied. "Requires" comes from `go mod graph` edges, counting the main module and the selected version of each module only, since other versions aren't built.

## Limits

- **It checks directives, not code.** A held-back module may still build and pass tests. Whether the older code is wrong for the module that asked for more is for you to decide. The report shows adjacent comment lines above a problematic replace when they are available.
- **Each module is read on its own.** Replaces in a `go.work` file aren't checked, and a replace in a dependency's go.mod has no effect, as in Go itself.
- **A go.mod cut exactly at the end of a line is still a valid go.mod.** The tool checks the directives that are there. Cuts inside a line or a block make the go command fail, which exits 3.
- **Snapshots without `snapshot.json` aren't accepted.** Outputs you saved by hand can't be checked for cuts, so make them with `-save`.
- **Fork and `+incompatible` replacements are notes.** Versions of different paths, or `+incompatible` tags against module versions, can't be ranked by version alone.
- go.mod and the go command's output name your private modules. `replacedrift` reads them locally and sends nothing anywhere itself, but `go list` contacts your `GOPROXY` for go.mod files it doesn't have, and Claude sends what it reads to its model.

## FAQ

**Why didn't my Dependabot or Renovate update take effect in Go?** If go.mod has a `replace` for that module with a version, the replace wins over the require line Dependabot changed. Run `replacedrift` in the module. A held-back finding that says only this module's require line asks for the newer version is that case.

**Does a replace directive apply to modules that import mine?** No. Go applies `replace` and `exclude` only in the main module. Code that imports your module gets the versions the graph selects, so a replace you rely on for a fix doesn't reach your users.

**Why does `go install module@version` fail with "contains one or more replace directives"?** The go command refuses to install a module at a version when its go.mod has replace directives. The `local` and other replace findings show which ones are there.

**How do I find unused replace directives in go.mod?** `go mod tidy` doesn't remove them. `replacedrift` lists replaces of modules that aren't in the build list as `unused`, and excludes nobody requires as `exclude-unused`.

**Is it a linter for go.mod?** It doesn't enforce a policy such as "no replaces". Tools like `gomoddirectives` in golangci-lint do that. `replacedrift` asks the go command what each directive does today.

**Is it an MCP server?** No. It's a skill with Go source and a CLI, so Go is all it needs.

## Tested on

- **The go command itself:** the integration tests in `tests/` serve the made-up modules in `examples/modules` through a file-based `GOPROXY`, run `replacedrift` on `examples/shop` and `examples/shop-fixed`, then build and run both programs to check that the version it says the build uses is the one that runs. They pass offline with Go 1.27.4 and Go 1.22.12 on Linux arm64.
- **Real projects:** cortex, thanos, cilium and rancher (snapshots in `examples/snapshots`), plus argo-cd, loki, k3s and etcd with `-r` over its 9 modules, all at their default branches on 2026-12-07. Every held-back finding was checked against `go list -m -json all` for the module. The rancher run found a false held-back for `k8s.io/client-go`, where the graph selects `v12.0.0+incompatible`, an old tag that semver ranks above v0.37.3, which led to the `incompatible` kind. etcd's local replaces and cilium's fork stay quiet under `-fail`.
- **Bad input exits 3:** each of the three outputs empty, blank, random bytes, cut in half, cut at a line end, cut between JSON objects, replaced by a go command error or by compiler errors, and swapped with another project's, each with the other two real, with and without `-fail`. In directory mode: an empty, blank, random, half or compiler-error go.mod, a missing go.mod or go.sum, and a require of a module that doesn't exist. A snapshot file edited, emptied or deleted after `-save`. These are unit tests in `plugin/scripts` and integration tests in `tests/`.

Not tested: Windows and macOS, private modules behind `GOPRIVATE` and authenticated proxies, modules in vendor mode with no module cache and no network (this exits 3), Go versions between 1.22 and 1.27 other than those two, a fresh Claude session using the skill, and `go run ...@v0.1.0`, which needs the published tag.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/replacedrift/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `replacedrift` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
