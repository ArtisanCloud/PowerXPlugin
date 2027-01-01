"""Verify the full Core 034 freeze and reproduce the Framework v1 HTTP rules."""
from hashlib import sha256
from pathlib import Path

SOURCE_COMMIT = "1b8b25d91a06dc44d2c05bb44cfccd9e68eac439"
PIN = "c91b0b4f238de3ad283e6af1019ec1c5c77c19b1011a3ceafd5dd762ef804638"
VERSION = "1.0.2"
PACKAGE = Path(__file__).resolve().parents[2] / "framework/backend/go/runtime/agentcontext"
MANIFEST = PACKAGE / "contract/core-034.SHA256SUMS"


def verify(root):
    listing = MANIFEST.read_bytes()
    if MANIFEST.is_symlink() or sha256(listing).hexdigest() != PIN:
        raise SystemExit("034_MANIFEST_CHANGED")
    if root and (root / "SHA256SUMS").read_bytes() != listing:
        raise SystemExit("034_UPSTREAM_MANIFEST_CHANGED")
    wire = (PACKAGE / "contract/wire.go").read_text().splitlines()
    for key, value in {"SchemaVersion": VERSION, "SourceCommit": SOURCE_COMMIT,
                       "ManifestSHA256": PIN}.items():
        if f'const {key} = "{value}"' not in wire:
            raise SystemExit("034_GO_PIN_MISMATCH " + key)
    known = {}
    for row in listing.decode().splitlines():
        digest, name = row.split(maxsplit=1)
        known[Path(name)] = digest
        if root:
            source = root / name
            if source.is_symlink() or sha256(source.read_bytes()).hexdigest() != digest:
                raise SystemExit("034_UPSTREAM_MISMATCH " + name)

    for upstream, dest in (("contracts", "contract/schemas"), ("fixtures", "testdata")):
        expected = {p.name: digest for p, digest in known.items() if p.parent == Path(upstream)}
        paths = list((PACKAGE / dest).iterdir())
        if any(p.is_symlink() or not p.is_file() for p in paths):
            raise SystemExit("034_UNEXPECTED_ENTRY " + dest)
        actual = {p.name: sha256(p.read_bytes()).hexdigest() for p in paths}
        if not expected or expected != actual:
            raise SystemExit("034_ARTIFACT_MISMATCH " + dest)
        print(dest, len(actual), "OK")


def http_table(write=False):
    """Project the pinned HTTP surface into data for the dependency-free client."""
    import json
    import yaml

    spec = (PACKAGE / "contract/schemas/openapi.yaml").read_bytes()
    api = yaml.safe_load(spec)
    if api["info"]["version"] != VERSION:
        raise SystemExit("034_OPENAPI_VERSION_MISMATCH")
    resources = {
        "./" + p.name: json.loads(p.read_bytes())
        for p in sorted((PACKAGE / "contract/schemas").glob("*.schema.json"))
    }
    rules = []
    index = {}

    def compact(v):
        return json.dumps(v, separators=(",", ":"), ensure_ascii=True)

    def register(node):
        if "$ref" in node:
            if len(node) != 1:
                raise ValueError(node)
            name, _, fragment = node["$ref"].partition("#")
            target = resources[name]
            if fragment:
                for part in fragment.lstrip("/").split("/"):
                    target = target[part]
            return register(target)
        rule = {}
        for key, value in node.items():
            if key in ("$schema", "$defs", "$id", "title", "default"):
                continue
            if key == "properties":
                value = {k: register(v) for k, v in value.items()}
            elif key in ("items", "if", "then", "else", "not"):
                value = register(value)
            elif key in ("allOf", "oneOf"):
                value = [register(v) for v in value]
            elif key not in ("additionalProperties", "required", "enum", "const", "type",
                              "maximum", "minimum", "minLength", "maxLength", "pattern",
                              "format", "minItems", "maxItems", "uniqueItems"):
                raise ValueError(key)
            rule[key] = value
        canonical = compact(rule)
        if canonical not in index:
            index[canonical] = len(rules)
            rules.append(canonical)
        return index[canonical]

    operations = {}
    for path, methods in api["paths"].items():
        for method, op in methods.items():
            params = {p["name"]: p["schema"] for p in op["parameters"] if p["in"] == "query"}
            req = op.get("requestBody")
            res = op["responses"]["200"]["content"]["application/json"]["schema"]
            operations[op["operationId"]] = {
                "path": api["servers"][0]["url"] + path,
                "method": method.upper(),
                "query": register({"type": "object", "properties": params, "additionalProperties": False}),
                "body": register(req["content"]["application/json"]["schema"]) if req else None,
                "response": register(res),
            }
    names = {n: register(resources["./" + n + ".schema.json"]) for n in ("events", "error", "skill-manifest")}
    result = [
        f"// Generated from the pinned 034 v{VERSION} OpenAPI. Run check-agent-context-contract.py --write-http.",
        "import type { WireRule } from './agent-context-wire'",
        f"export const schemaVersion = '{VERSION}' as const",
        "export const httpMethods = {",
        *(f"  {name}: {compact(entry)}," for name, entry in operations.items()),
        "} as const",
        f"export const resources = {compact(names)} as const",
        "export const rules: readonly WireRule[] = [",
        *("  " + source + "," for source in rules),
        "]",
    ]
    dest = PACKAGE.parents[3] / "frontend/nuxt/framework-client/agent-context-http.ts"
    content = "\n".join(result) + "\n"
    if write:
        if dest.is_symlink():
            raise SystemExit("034_GENERATED_LINK")
        dest.write_text(content)
    if not dest.is_file() or dest.is_symlink() or dest.read_text() != content:
        raise SystemExit("034_CLIENT_MISMATCH")
    print("HTTP", len(operations), "rules", len(rules), "OK")


if __name__ == "__main__":
    import argparse

    parser = argparse.ArgumentParser()
    parser.add_argument("spec", type=Path, nargs="?", help="Also verify every source file in the Core freeze")
    parser.add_argument("--write-http", action="store_true")
    args = parser.parse_args()
    verify(args.spec)
    http_table(args.write_http)
