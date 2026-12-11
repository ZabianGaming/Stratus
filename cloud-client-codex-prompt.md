# Initial Codex prompt — Cloud Desktop Client

Read `cloud-client-design.md` completely, including Sections 18 and 19, which supersede earlier storage assumptions. Treat it as the project specification. Begin Phase 0 only: research, source-level audits and disposable proofs of concept. Do not start full application implementation or access the production pCloud account without explicit authorization.

The goal is a lightweight, self-healing Windows pCloud replacement for four to five computers, with persistent authentication, stable local paths, full local mirrors, hybrid per-folder pinning and on-demand access, plus arbitrary local-to-cloud folder pairs. Fully local files must remain accessible when the application or network fails. Hybrid is a V1 requirement, not an optional future feature.

Reuse first. Inspect the existing repository and audit Rclone, its pCloud backend and Bisync, WinFsp, the CFAPI prototypes linked from Rclone issue #6051, Nextcloud/ownCloud Windows VFS, Microsoft CloudMirror, Orbit and other viable existing clients. Verify repository identities, licenses, commits, source paths, maintenance and actual Windows behavior. Prefer unmodified upstream components, then thin adapters, then forks, and only build new functionality when justified. Rust/Tauri is a candidate, not a mandate.

Produce:
1. `docs/research/` with source-linked audits, ranked feature matrix and REUSE/EXTEND/FORK/BUILD decisions.
2. Disposable proof-of-concept scripts and reproducible test results for persistent authentication, worker recovery, native stable paths, CFAPI hydration/pinning/eviction, folder pairs, migration and multi-device conflicts. Use fake/local fixtures first; live sandbox tests require authorization and credentials handled securely.
3. ADRs covering base project, storage backend, sync ownership, credential persistence, process topology, cache policy, cross-device consistency, IPC and migration. Explicitly address overlapping folder pairs and avoid multiple engines writing the same subtree.
4. A phased implementation backlog with acceptance criteria, test gates, dependencies, blockers and owner decisions. Include four/five-device validation and performance comparisons against the official client and native disk.
5. An `AGENTS.md` encoding the reuse-first, data safety, security, testing and documentation rules from the specification.

Do not claim untested capabilities. Do not clear valid credentials on transient failures, propagate deletes from unavailable roots, evict dirty files, or run destructive tests on real data. Preserve conflicting versions. Keep the existing design document current and record any proposed deviation in an ADR. If an existing project satisfies most requirements, prioritize adapting it rather than starting over. Ask only questions that materially block safe progress. Stop after Phase 0 findings and present the recommended architecture and next implementation steps for review.
