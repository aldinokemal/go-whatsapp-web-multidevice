"""Check the default GOWA Markdown layout and the technical content of a prose edit."""

import argparse
import re
from collections import Counter
from pathlib import Path


REPO = "https://github.com/aldinokemal/go-whatsapp-web-multidevice"
SECTIONS = ("## ✨ Features", "## 🐛 Bug Fixes", "## 🔧 Technical Improvements")
CHANGES = "## What's Changed"
PEOPLE = "## Contributors"
FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})[^\n]*\n.*?^ {0,3}\1[ \t]*$", re.M | re.S)
THEME = re.compile(r"[\u2600-\u27bf\U0001f000-\U0001faff]\S* \*\*\S.*\*\*")
CREDIT = re.compile(
    r"\* .+ \(\[.+?\]\(https://github\.com/[^ )]+/(?:commit|pull)/[^ )]+\)\)"
    r" by @[\w-]+(?:\[bot\])?"
)


def check(text, previous, tag):
    # Examples can contain headings or horizontal rules of their own.
    blocks = [m[0] for m in FENCE.finditer(text)]
    prose = FENCE.sub("[code]", text).strip()
    if re.search(r"^ {0,3}(?:`{3,}|~{3,})", prose, re.M):
        raise ValueError("unclosed code fence")
    title = f"## What's New in {tag}"
    footer = f"**Full Changelog**: {REPO}/compare/{previous}...{tag}"
    if not prose.startswith(title + "\n") or prose.splitlines()[-1] != footer:
        raise ValueError("check the release title and Full Changelog range")

    layout = re.findall(r"^(?:#{1,2} .*|---)$", prose, re.M)
    expected = [title]
    for section in SECTIONS:
        if section in layout:
            expected.extend(["---", section])
    if "## Upgrade Notes" in layout:
        expected.append("## Upgrade Notes")
    expected.extend(["---", CHANGES, PEOPLE])
    if layout != expected:
        raise ValueError(f"expected these headings and separators in order: {expected}")

    # The heading order is known. Check the theme and populated sections separately.
    parts = re.split(r"^## .+$", prose, flags=re.M)[1:]
    intro = parts[0].strip().splitlines()
    if not intro or not THEME.fullmatch(intro[0]):
        raise ValueError("expected an emoji and bold theme after the release title")
    if not any(line.strip() not in ("", "---") for line in intro[1:]):
        raise ValueError("missing summary paragraph")
    for heading, body in zip((h for h in layout if h != "---"), parts):
        if not any(line.strip() and line != "---" and not line.startswith("### ")
                   for line in body.splitlines()):
            raise ValueError(f"empty section: {heading}")

    changes = [s for s in parts[-2].splitlines() if s.strip()]
    if not all(CREDIT.fullmatch(line) for line in changes):
        raise ValueError("expected linked commit or PR bullets with author credits")
    contributors = [s for s in parts[-1].splitlines() if s.strip() and s != footer]
    if not contributors or not all(
        re.fullmatch(r"\* \[@([\w-]+)\]\(https://github\.com/\1\)", line)
        for line in contributors
    ):
        raise ValueError("expected a linked contributor handle")

    return {
        "section order": layout,
        "subheadings": re.findall(r"^### .+$", prose, re.M),
        "theme emoji": intro[0].split()[0],
        "code blocks": blocks,
        "inline code": Counter(re.findall(r"`+[^`\n]+`+", prose)),
        "link targets": Counter(re.findall(r"\]\(([^)\n]+)\)", prose)),
        "changes and contributors": prose.split("\n" + CHANGES + "\n", 1)[1],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("previous", help="previous release tag")
    parser.add_argument("tag", help="target release tag")
    parser.add_argument("notes", type=Path)
    parser.add_argument("--before", type=Path, help="structured draft before the prose pass")
    args = parser.parse_args()
    try:
        result = check(args.notes.read_text(encoding="utf-8"), args.previous, args.tag)
        if args.before:
            before = check(args.before.read_text(encoding="utf-8"), args.previous, args.tag)
            changed = [field for field in before if before[field] != result[field]]
            if changed:
                raise ValueError("changed during prose edit: " + ", ".join(changed))
    except (ValueError, OSError) as error:
        parser.error(str(error))
    print(f"Checked GOWA notes for {args.previous}...{args.tag}")


if __name__ == "__main__":
    main()
