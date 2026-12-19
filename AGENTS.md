# Hypermesh CLI agent notes

Standing engineering, deployment, tagging, and AI workflow rules live in [FyberLabs/infra `AGENTS.md`](https://github.com/FyberLabs/infra/blob/main/AGENTS.md). Public product design, architecture, and the feature roadmap live in [hyperme-sh/docs](https://github.com/hyperme-sh/docs).

## Repository-specific instructions

- **Scope:** Change only this repository (`hyperme-sh/cli`). Go module and image coordinates stay `github.com/hyperme-sh/hypermesh-cli` and `ghcr.io/hyperme-sh/hypermesh-cli/runtime` until an owner-approved rename.
- **Layout:** User-facing usage is in [README.md](README.md). Contributor and API mapping notes are in [DESIGN.md](DESIGN.md).
- **Release line:** Checked-in `VERSION` holds `MAJOR.MINOR` only. Merges to `main` auto-allocate the next patch git tag and publish that `vX.Y.Z` plus `latest` to GHCR and ACR. PRs bump `VERSION` only for minor or major changes, never patch.
- **CI boundary:** On pull requests, run unit and contract tests only (`go test`, `tests_tools`, workflow contract scripts). Do not run integration, end-to-end, or full-flow tests on hosts, VMs, or shared TEST from this repo.
- **Container publication:** `.github/workflows/container.yml` qualifies the runtime on PRs without registry write. On `main` it publishes semver tags and `latest` only—no `:test` or `:prod` channel aliases.
- **Claims:** Before pushing to or reworking a PR or issue for this repo, follow infra R4 (claim label and `agent-claim` comment).