# Hoptern development

- Read the relevant package and docs/DEVELOPMENT.md before editing. Keep changes scoped to the requested feature.
- Use the root Go module, the existing build script and the mygo_noinspector build tag. Keep release binaries and native downloads out of Git.
- Preserve profile IDs, host-key checks, per-shell channel isolation and cleanup on disconnect. Do not log credentials or terminal content. Use temporary loopback fixtures for SSH tests.
- Use the existing brand and Lucide assets. Keep zoom, keyboard focus and theme changes independent of session lifetime. Human review covers visual polish.
- Run focused functional tests for changed behavior. Describe any untested platform or path accurately. Keep run logs, milestone reports and local prompts out of tracked project docs.
- Keep README.md and README.zh-CN.md aligned with shipped behavior. Record durable architectural decisions in docs/. Do not commit synthetic demo data as user configuration.
