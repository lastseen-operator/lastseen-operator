#!/usr/bin/env python3
"""Generate the CRD reference pages under docs/reference/ from config/crd/bases/*.yaml.

The generated Markdown is a pure function of the CRD files: no timestamps, no
network, no cluster. That keeps the drift check (--check) reliable.

Usage:
  hack/sync-crd-docs.py            write docs/reference/<kind>.md for every CRD
  hack/sync-crd-docs.py --check    exit 1 and print a diff if any page is stale

Requires PyYAML (installed by `make docs-venv`).
"""

from __future__ import annotations

import argparse
import difflib
import glob
import os
import sys

try:
    import yaml
except ImportError:  # pragma: no cover - environment problem, not a logic path
    sys.stderr.write(
        "sync-crd-docs: PyYAML is not installed. Run `make docs-venv` first "
        "(it creates .venv-docs and installs docs/requirements.txt).\n"
    )
    sys.exit(2)

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
CRD_GLOB = os.path.join(ROOT, "config", "crd", "bases", "*.yaml")
OUT_DIR = os.path.join(ROOT, "docs", "reference")

# Hand-maintained cross-links, relative to docs/reference/. Every target must exist.
SEE_ALSO = {
    "CredentialRotation": [
        ("Quickstart", "../quickstart.md"),
        ("The verdict model", "../concepts/verdict-model.md"),
        ("Reason codes", "../REASON_CODES.md"),
    ],
    "ProviderConfig": [
        ("Create a PostgreSQL audit role", "../how-to/postgresql-audit-role.md"),
        ("Architecture", "../concepts/architecture.md"),
    ],
}


def one_line(text: str | None) -> str:
    """Collapse a CRD description to one line that is safe inside a table cell."""
    if not text:
        return ""
    text = " ".join(text.split())
    text = text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
    return text.replace("|", "\\|")


def code(text: object) -> str:
    """Inline code that survives a table cell on both MkDocs and GitHub.

    A literal pipe inside a code span breaks GitHub tables, and a backslash-escaped
    pipe shows its backslash on MkDocs. So text that contains a pipe is emitted as
    an HTML <code> element with numeric entities, which no Markdown parser treats
    as a cell separator or as an escape.
    """
    text = str(text)
    if "|" not in text:
        return "`" + text + "`"
    entities = {"&": "&amp;", "<": "&lt;", ">": "&gt;", "|": "&#124;", "\\": "&#92;",
                "*": "&#42;", "_": "&#95;", "`": "&#96;", "[": "&#91;", "]": "&#93;"}
    return "<code>" + "".join(entities.get(ch, ch) for ch in text) + "</code>"


def type_label(schema: dict) -> str:
    typ = schema.get("type", "object")
    fmt = schema.get("format")
    if typ == "array":
        item = schema.get("items", {})
        inner = type_label(item)
        return f"array of {inner}"
    if fmt:
        return f"{typ} ({fmt})"
    return typ


def list_semantics(schema: dict) -> str | None:
    lt = schema.get("x-kubernetes-list-type")
    if not lt:
        return None
    keys = schema.get("x-kubernetes-list-map-keys")
    if keys:
        return f"list type {lt} (key: {', '.join(keys)})"
    return f"list type {lt}"


def constraints(schema: dict, prefix: str = "") -> list[str]:
    out: list[str] = []
    if "enum" in schema:
        out.append(prefix + "one of " + ", ".join(code(v) for v in schema["enum"]))
    if "pattern" in schema:
        out.append(prefix + "pattern " + code(schema["pattern"]))
    if "minLength" in schema:
        out.append(prefix + f"min length {schema['minLength']}")
    if "maxLength" in schema:
        out.append(prefix + f"max length {schema['maxLength']}")
    if "minimum" in schema:
        out.append(prefix + f"minimum {schema['minimum']}")
    if "maximum" in schema:
        out.append(prefix + f"maximum {schema['maximum']}")
    if "minItems" in schema:
        out.append(prefix + f"min items {schema['minItems']}")
    if "maxItems" in schema:
        out.append(prefix + f"max items {schema['maxItems']}")
    sem = list_semantics(schema)
    if sem:
        out.append(sem)
    if schema.get("x-kubernetes-preserve-unknown-fields"):
        out.append("unknown fields preserved")
    return out


def full_constraints(schema: dict) -> str:
    parts = constraints(schema)
    if schema.get("type") == "array":
        parts += constraints(schema.get("items", {}), prefix="each item: ")
    cel = schema.get("x-kubernetes-validations")
    if cel:
        parts.append(f"{len(cel)} CEL rule(s), see below" if len(cel) > 1 else "1 CEL rule, see below")
    return "; ".join(parts)


def default_label(schema: dict) -> str:
    if "default" not in schema:
        return ""
    value = schema["default"]
    if isinstance(value, bool):
        return code("true" if value else "false")
    if value == {} or value == []:
        return code(str(value).replace("'", '"'))
    return code(value)


def sorted_props(schema: dict) -> list[tuple[str, dict]]:
    required = set(schema.get("required", []))
    props = schema.get("properties", {})
    return sorted(props.items(), key=lambda kv: (kv[0] not in required, kv[0]))


class Collector:
    def __init__(self) -> None:
        self.rows: list[tuple[str, str, str, str, str, str]] = []
        self.rules: list[tuple[str, str, str, str]] = []

    def add_rules(self, path: str, schema: dict) -> None:
        for rule in schema.get("x-kubernetes-validations", []) or []:
            self.rules.append(
                (
                    path,
                    rule.get("rule", ""),
                    rule.get("message", ""),
                    rule.get("reason", ""),
                )
            )

    def walk(self, schema: dict, path: str) -> None:
        required = set(schema.get("required", []))
        for name, prop in sorted_props(schema):
            p = f"{path}.{name}"
            self.rows.append(
                (
                    p,
                    type_label(prop),
                    "yes" if name in required else "no",
                    default_label(prop),
                    full_constraints(prop),
                    one_line(prop.get("description")),
                )
            )
            self.add_rules(p, prop)
            if prop.get("type") == "object" and "properties" in prop:
                self.walk(prop, p)
            elif prop.get("type") == "array":
                item = prop.get("items", {})
                if item.get("type") == "object" and "properties" in item:
                    self.add_rules(p + "[]", item)
                    self.walk(item, p + "[]")


def table(header: list[str], rows: list[tuple]) -> list[str]:
    lines = ["| " + " | ".join(header) + " |", "|" + "|".join("---" for _ in header) + "|"]
    for row in rows:
        cells = [c if c else "-" for c in row]
        lines.append("| " + " | ".join(cells) + " |")
    return lines


def render(crd: dict, source: str) -> str:
    spec = crd["spec"]
    kind = spec["names"]["kind"]
    group = spec["group"]
    out: list[str] = []
    out.append(
        f"<!-- GENERATED by hack/sync-crd-docs.py from {source}. "
        "Do not edit by hand; run `make sync-docs`. -->"
    )
    out.append(f"# {kind}")
    out.append("")

    version = next((v for v in spec["versions"] if v.get("storage")), spec["versions"][0])
    root = version["schema"]["openAPIV3Schema"]
    if root.get("description"):
        out.append(one_line(root["description"]).replace("\\|", "|"))
        out.append("")

    out.append("## Identity")
    out.append("")
    ident = [
        ("API version", code(f"{group}/{version['name']}")),
        ("Kind", code(kind)),
        ("Plural resource", code(spec["names"]["plural"])),
        ("Scope", spec["scope"]),
        ("Status subresource", "yes" if "status" in (version.get("subresources") or {}) else "no"),
    ]
    out += table(["Property", "Value"], ident)
    out.append("")

    cols = version.get("additionalPrinterColumns")
    if cols:
        out.append("## `kubectl get` columns")
        out.append("")
        out += table(
            ["Column", "Type", "Source"],
            [(c["name"], c.get("type", ""), code(c["jsonPath"])) for c in cols],
        )
        out.append("")

    out.append(
        "In the tables below, **Required** means required inside the object that "
        "contains the field. A field under an optional object is only needed when "
        "that object is set. The standard `apiVersion`, `kind` and `metadata` "
        "fields are omitted."
    )
    out.append("")

    header = ["Field", "Type", "Required", "Default", "Validation", "Description"]
    for section in ("spec", "status"):
        sschema = root.get("properties", {}).get(section)
        if not sschema:
            continue
        col = Collector()
        col.add_rules(section, sschema)
        col.walk(sschema, section)
        out.append(f"## {section.capitalize()}")
        out.append("")
        if sschema.get("description"):
            out.append(one_line(sschema["description"]).replace("\\|", "|"))
            out.append("")
        rows = [(code(r[0]), r[1], r[2], r[3], r[4], r[5]) for r in col.rows]
        out += table(header, rows)
        out.append("")
        if col.rules:
            out.append(f"### {section.capitalize()} validation rules (CEL)")
            out.append("")
            out.append(
                "The API server enforces these rules when you create or update the "
                "object. A rejected request returns the message shown."
            )
            out.append("")
            out += table(
                ["Applies to", "Rule", "Message", "Reason"],
                [(code(p), code(r), one_line(m), code(why) if why else "") for p, r, m, why in col.rules],
            )
            out.append("")

    links = SEE_ALSO.get(kind)
    if links:
        out.append("## See also")
        out.append("")
        for title, target in links:
            out.append(f"- [{title}]({target})")
        out.append("")

    return "\n".join(out).rstrip("\n") + "\n"


def load_crds() -> list[tuple[str, dict]]:
    paths = sorted(glob.glob(CRD_GLOB))
    if not paths:
        sys.stderr.write(f"sync-crd-docs: no CRDs found at {CRD_GLOB}. Run `make manifests` first.\n")
        sys.exit(2)
    crds = []
    for path in paths:
        with open(path, encoding="utf-8") as fh:
            doc = yaml.safe_load(fh)
        if not doc or doc.get("kind") != "CustomResourceDefinition":
            sys.stderr.write(f"sync-crd-docs: {path} is not a CustomResourceDefinition.\n")
            sys.exit(2)
        crds.append((os.path.relpath(path, ROOT), doc))
    return crds


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--check", action="store_true", help="do not write; fail if a page is stale")
    args = ap.parse_args()

    stale = False
    for source, crd in load_crds():
        kind = crd["spec"]["names"]["kind"]
        target = os.path.join(OUT_DIR, kind.lower() + ".md")
        want = render(crd, source)
        if args.check:
            have = ""
            if os.path.exists(target):
                with open(target, encoding="utf-8") as fh:
                    have = fh.read()
            if have != want:
                stale = True
                rel = os.path.relpath(target, ROOT)
                sys.stderr.write(f"sync-crd-docs: {rel} is out of date with {source}.\n")
                diff = difflib.unified_diff(
                    have.splitlines(), want.splitlines(), fromfile=rel, tofile=rel + " (regenerated)", lineterm=""
                )
                for i, line in enumerate(diff):
                    if i >= 60:
                        sys.stderr.write("... (diff truncated)\n")
                        break
                    sys.stderr.write(line + "\n")
        else:
            os.makedirs(OUT_DIR, exist_ok=True)
            with open(target, "w", encoding="utf-8", newline="\n") as fh:
                fh.write(want)
            print(f"wrote {os.path.relpath(target, ROOT)}")
    if stale:
        sys.stderr.write("Fix: run `make sync-docs` and commit the result.\n")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
