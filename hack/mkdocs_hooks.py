"""MkDocs hooks for the Lastseen documentation site.

1. Strip the test tags from code fences before rendering.
   docs/docs_test.go requires every ```yaml fence to carry a tag such as
   `lastseen-example`, and scripts/test-quickstart.sh runs the ```bash fences tagged
   `quickstart-run`. The tags are for those tests; readers should just see
   `yaml` or `bash`, and the site must not depend on how a fence parser treats
   extra words after the language.

2. Rewrite relative links that leave docs/ (for example ../SECURITY.md or
   ../config/crd/bases) to GitHub URLs when the target exists in the repository.
   MkDocs cannot resolve those itself. A link whose target does not exist
   anywhere in the repository is left alone, so `mkdocs build --strict` still
   fails on it. That is the dead-link check.
"""

from __future__ import annotations

import os
import re

_FENCE_TAG = re.compile(
    r"^(?P<indent>[ \t]*)(?P<fence>`{3,})(?P<lang>yaml|bash)[ \t]+"
    r"(?:lastseen-[A-Za-z0-9-]+|quickstart-run)[ \t]*$"
)
_FENCE_ANY = re.compile(r"^[ \t]*(`{3,}|~{3,})")
_INLINE_LINK = re.compile(r"(\]\()(?P<target>[^)\s]+)(?P<title>\s+\"[^\"]*\")?(\))")
_REF_LINK = re.compile(r"^(?P<head>\[[^\]]+\]:[ \t]*)(?P<target>\S+)(?P<rest>.*)$")


def _is_external(target: str) -> bool:
    return bool(re.match(r"^[A-Za-z][A-Za-z0-9+.-]*:", target)) or target.startswith(("/", "#"))


def _rewrite_target(target: str, page_src_uri: str, docs_dir: str, repo_root: str, repo_url: str) -> str:
    if _is_external(target):
        return target
    path, hash_, anchor = target.partition("#")
    path = path.split("?", 1)[0]
    if not path:
        return target
    rel_to_docs = os.path.normpath(os.path.join(os.path.dirname(page_src_uri), path))
    if not rel_to_docs.startswith(".."):
        return target  # inside docs/: MkDocs validates it
    abs_path = os.path.normpath(os.path.join(docs_dir, rel_to_docs))
    if os.path.commonpath([abs_path, repo_root]) != repo_root or not os.path.exists(abs_path):
        return target  # genuinely dead: let --strict report it
    repo_rel = os.path.relpath(abs_path, repo_root).replace(os.sep, "/")
    kind = "tree" if os.path.isdir(abs_path) else "blob"
    return f"{repo_url}/{kind}/main/{repo_rel}" + (hash_ + anchor if hash_ else "")


def on_page_markdown(markdown, page, config, files):
    docs_dir = os.path.abspath(config["docs_dir"])
    repo_root = os.path.dirname(docs_dir)
    repo_url = config["repo_url"].rstrip("/")
    out = []
    in_fence = False
    for line in markdown.split("\n"):
        m = _FENCE_TAG.match(line)
        if m and not in_fence:
            line = f"{m['indent']}{m['fence']}{m['lang']}"
        if _FENCE_ANY.match(line):
            in_fence = not in_fence
            out.append(line)
            continue
        if in_fence:
            out.append(line)
            continue

        def inline(mo):
            new = _rewrite_target(mo["target"], page.file.src_uri, docs_dir, repo_root, repo_url)
            return f"{mo.group(1)}{new}{mo['title'] or ''}{mo.group(4)}"

        line = _INLINE_LINK.sub(inline, line)
        rm = _REF_LINK.match(line)
        if rm:
            new = _rewrite_target(rm["target"], page.file.src_uri, docs_dir, repo_root, repo_url)
            line = f"{rm['head']}{new}{rm['rest']}"
        out.append(line)
    return "\n".join(out)
