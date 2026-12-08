## Summary

<!-- What does this PR do, and why? Link issues: closes #123 -->

## Test plan

<!-- Check what you actually ran. Unchecked boxes will be asked about. -->

- [ ] `go build ./...` and `go vet ./...` clean
- [ ] `go test ./...` passes — new or changed behavior has tests
- [ ] `goose up` + `goose down` clean on a scratch database (if migrations changed)
- [ ] Smoke-tested the affected path end-to-end — describe below

## License hygiene (required)

- [ ] I wrote this code myself, or it is permissively licensed (MIT / Apache-2.0 / BSD) and attributed
- [ ] This PR copies **no code** from AGPL-3.0 or clause-restricted projects (Plunk, useSend, Reloop, Resend, Nightmail) — see docs/architecture.md

## Notes for reviewers

<!-- Trade-offs, shortcuts, follow-ups. Mark deliberate shortcuts with their upgrade path. -->
