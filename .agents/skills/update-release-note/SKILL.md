---
name: update-release-note
description: Draft, review or update GitHub release notes. For GOWA server releases, use the standard English format with Humanizer prose, including the notes step of an authorized release.
---

# Update release notes

Resolve the repository and tag from the request or calling release workflow.
Clarify only an ambiguous target. Use that explicit repository and tag throughout.
Handle each release interval and readback separately. Read the current body
(if already published) and the preceding stable release on that line with `gh release view <tag> --repo <owner/repo> --json name,body,url`.
Inspect the commits, PRs and credits between their tags. Use the tagged
source for published releases. For a pre-release draft, identify the actual
candidate revision. Preserve compatibility, experimental and retry caveats.
A WhatsApp acknowledgement alone cannot establish recipient delivery.

For `aldinokemal/go-whatsapp-web-multidevice`, apply the format and prose pass below
automatically. A generated changelog or an older release with different headings
is evidence of content only. For other repositories follow their conventions.
Explicit requests for a different format take precedence.

## Default GOWA format

Use [v10.3.0](https://github.com/aldinokemal/go-whatsapp-web-multidevice/releases/tag/v10.3.0)
as a worked example of the [v9.7.0](https://github.com/aldinokemal/go-whatsapp-web-multidevice/releases/tag/v9.7.0)
format. Derive each release's theme and examples from its own changes.

Keep this order and these heading styles.

1. `## What's New in <tag>`.
2. A short emoji-led, bold theme line, followed by a paragraph summarizing the
   release's user-visible changes.
3. `---`, then `## ✨ Features`. Group related features under descriptive `###`
   headings with supporting PR links and concise behavior bullets.
4. `---`, then `## 🐛 Bug Fixes`. Use the same subsection and bullet style to
   explain the corrected behavior and its impact.
5. `---`, then `## 🔧 Technical Improvements`. Summarize dependencies,
   infrastructure, documentation, and maintenance changes with evidence links.
6. `## Upgrade Notes` when there are compatibility changes, changed defaults,
   migration steps, or relevant limitations. State the affected settings and
   required operator action. Omit this section when there is nothing to report.
7. `---`, then `## What's Changed`. List the commits/PRs in the release interval
   as `* <title> ([#<number>](<PR URL>)) by @<author>`. For changes without a PR,
   use a linked short commit SHA in place of the PR link.
8. `## Contributors`. List verified human contributors as linked GitHub handles,
   including credited co-authors when their identities are confirmed.
9. End with `**Full Changelog**: <repository URL>/compare/<previous tag>...<tag>`.

Omit empty feature, fix or technical sections together with their separators.
Group verified changes under the appropriate headings. Preserve accurate details
and links from the current body. Save this evidence-checked, structured draft in
a temporary file before editing the prose. Use a separate file for the final text.

## Humanizer pass

Load the installed `humanizer:humanizer` skill in embedded mode automatically
(also available as `humanizer`, typically at `~/.agents/skills/humanizer/SKILL.md`).
Apply it to English prose only. Describe what changed for the reader, use a
concrete example where helpful and explain any action needed to upgrade.
Keep the final text direct and specific. Return only the finished version.

This template controls formatting even when general style advice suggests
removing decoration. Preserve the exact headings and order, emoji, bold theme
format, separators, attribution lists and Full Changelog line. Keep code, paths,
commands, URLs, versions, numbers and caveats intact. If Humanizer is unavailable,
disclose that limitation and apply these prose guidelines manually.

## Check the final draft

For the default server format, run the bundled read-only
[checker](scripts/check_notes.py) from the server root with the actual tags
and temporary Markdown paths. Use Python 3.9 or later.

```sh
python3 .agents/skills/update-release-note/scripts/check_notes.py \
  "$previous_tag" "$tag" "$final" --before "$structured"
```

For an audit of published notes, omit `--before`. For an edit, compare against
the complete structured draft, even when the published body was incomplete.
Resolve validation failures before publishing. Separately verify factual claims,
examples, numbers, required upgrade actions and contributor completeness against
the release interval. For an explicitly requested custom layout or a different
repository, review against that target's format instead.

## Publish and verify

- A review or draft stops without remote writes. Edit only an existing release
  covered by an explicit update request or an authorized release workflow that
  includes notes. Reuse the caller's authorization for that tag. Never create
  a release, change metadata, or move a tag as part of this step.
- For a new server release, wait for both GoReleaser jobs in
  `.github/workflows/release.yml` to succeed on the matching tag and SHA.
  If either fails or is skipped, leave the body untouched. Report the build
  status and draft separately.
- Immediately before editing, read the release again with
  `gh release view <tag> --repo <owner/repo> --json tagName,name,body,url,publishedAt,isDraft,isPrerelease,assets`.
  If the body already matches the checked draft, return its URL. If it changed while drafting,
  reconcile the intervening edits and repeat the checks before writing.
- Publish only the body with
  `gh release edit <tag> --repo <owner/repo> --notes-file <final>`.
  Read the same fields back. Require an exact Markdown match and unchanged title,
  tag, publication state, timestamp and asset IDs, names, sizes and digests.
  If the CLI omits asset metadata, compare the corresponding GitHub release
  API fields before and after the edit. Report missing evidence or mismatches
  without resubmitting. Return the verified URL before a coordinated search refresh.
