---
name: new-release
description: Publish a stable GOWA server release and its structured English release notes. Use only for an explicit $new-release vX.Y.Z invocation.
---

# New release

Publish from a clean, current `main` checkout of
`aldinokemal/go-whatsapp-web-multidevice`: update only `AppVersion`, validate, commit,
push `main`, push the matching tag, and verify the release created by `release.yml`.
After successful publication, apply [update-release-note](../update-release-note/SKILL.md)
automatically. It controls the GOWA format and uses Humanizer for prose. Never
run `gh release create`.

## Input and boundaries

- Accept exactly one stable version matching `^v[0-9]+\.[0-9]+\.[0-9]+$`.
  Reject missing/extra arguments, surrounding whitespace, prereleases, and build
  metadata without normalizing them. Ask for a corrected `$new-release vX.Y.Z` invocation.
- Keep the explicit release gate: no source edits, commits, or pushes before the
  user replies exactly `yes` to the confirmation below. Reuse confirmation for
  the same checked release and scope. It covers the notes for this tag only.
  Respect explicit exclusions and any narrower prior authorization.
- Run Git/GitHub commands from `git rev-parse --show-toplevel`; run Go from `src/`.
  Never force-push or replace existing refs or releases. The notes step edits
  only the body of the release created by this run.
- Authentication, permission, network, or parsing failures do not prove absence.
  Stop on failed checks; do not repair repository state or retry failed publishing mutations.

## Preflight

1. Read all `origin` fetch and push URLs with `git remote get-url --all origin` and
   `git remote get-url --push --all origin`. Each must return exactly one nonempty URL.
   Resolve each with `gh repo view <url> --json nameWithOwner --jq .nameWithOwner`;
   both must equal the repository above. Require successful `gh auth status`.
2. Fetch `origin main --tags --prune`. Require branch `main`, clean
   `git status --porcelain=v1`, and `HEAD == origin/main`. Record the full `base_sha`
   and subject. In `src/config/settings.go`, require exactly one `AppVersion`
   declaration with a quoted stable `current_version` different from the requested version.
3. Establish tag/release absence: local `git show-ref --verify --quiet refs/tags/<version>`
   must exit `1`; remote `git ls-remote --exit-code --refs --tags <push_url> refs/tags/<version>`
   must exit `2`; `gh api -i repos/aldinokemal/go-whatsapp-web-multidevice/releases/tags/<version>`
   must return explicit HTTP `404`. A present ref/release or any other error stops the workflow.
4. Read OpenAPI `info.version` in `docs/openapi.yaml` and apply the
   [SDK transition rule](../../../docs/sdk/readme.md). Check that exact version
   on npm, the Go proxy, and Packagist. Also check the Go and PHP SDK tags, which
   can exist before their registries index them. An occupied version must
   explicitly record the same OpenAPI version in npm's
   `gowaSource.openapiVersion`, the tagged Go `GOWA-SOURCE.txt`, or the tagged
   PHP commit's `GOWA-OpenAPI-Version` trailer. Stop if an occupied version
   lacks matching provenance, or any lookup cannot be verified.
5. Check branch protection and applicable rules for `main` and the proposed tag.
   If a direct push would require an unauthorized bypass, stop before editing
   and report the required review or release path. Prior releases grant no bypass.
6. Show the repository, requested/current versions, full `base_sha` and subject.
   Explain that the tag triggers the repository's release workflows, including
   Docker and configured SDK dispatch. Include only the agreed actions in the
   confirmation. By default ask
   `Update AppVersion to <version>, commit, push main and tag <version>, then publish its English GOWA release notes with Humanizer after the release succeeds? [yes/no]`

## Publish after confirmation

Recheck preflight facts immediately before editing: URLs/repository/auth, clean
`main`, fresh `origin/main == HEAD == base_sha`, unchanged `current_version`, and
exact tag/release absence. Recheck branch and tag rules and repeat the SDK
version preflight. If any check fails, stop and report the failed check.

1. Replace only the quoted `AppVersion` value. Require `git diff --check` and verify
   that the entire diff is that one replacement in `src/config/settings.go`.
2. Run `go test ./...` from `src/` and require success. This validates the release
   candidate; do not also require an unchanged baseline suite before confirmation.
3. Stage only `src/config/settings.go`; verify the staged diff is still exactly
   that version replacement. Commit `chore(release): <version>` and record the full
   `release_sha`, which must differ from `base_sha`.
4. Push `origin HEAD:refs/heads/main`, fetch `origin main --tags --prune`, and require
   `HEAD == origin/main == release_sha`. Recheck local/remote tag and release absence.
5. Repeat the SDK version preflight immediately before tagging. If it passes,
   create `git tag <version> <release_sha>` and push only
   `origin refs/tags/<version>:refs/tags/<version>`.

## Verify the release and publish its notes

After the tag push, allow up to two minutes for `gh run list --workflow release.yml
--branch <version> --json databaseId,event,headSha,status,conclusion,url --limit 20`
to show a `push` run with `headSha == release_sha`. This deadline is for run
appearance, not build completion. Follow the matching run to a terminal result.
Check both `build-linux-windows` and `build-macos` in the run's jobs. Require
success for the run and both jobs. Report the URL and any failed or skipped builds.

Check `git ls-remote --refs origin refs/tags/<version>` against `release_sha`
for the lightweight tag created above. Read
`gh release view <version> --repo aldinokemal/go-whatsapp-web-multidevice --json tagName,isDraft,isPrerelease,url,publishedAt,targetCommitish`.
Require the exact tag, a publication date and both draft and prerelease flags
set to false. GitHub may report `main` as `targetCommitish`. Verify the remote tag and workflow SHA independently
of that label. Stop if a reported commit SHA conflicts with `release_sha`.

Once the matching run and both GoReleaser builds succeed, use
[update-release-note](../update-release-note/SKILL.md) for this repository and tag.
Pass the confirmed scope and verified release SHA. Publish the notes under that
confirmation unless excluded. Use the preceding stable tag on the same line
and the verified release commit, even if `main` has advanced. Return the release URL, workflow
result and notes verification separately. Do not dispatch a site refresh here.

## Failure

If only the notes fail, report the published release URL and whether drafting,
submission or readback failed. Keep the published release intact. Never restart
publication to fix an editorial issue.

On failure, report the failed check and completed mutations. After a commit/main
push, include local and freshly read remote SHA/status evidence. After a tag-push
failure, report exact local/remote refs as present, absent, or unknown on read errors.
Do not retry, reset, delete, or clean up failed publishing state; ask for direction.
