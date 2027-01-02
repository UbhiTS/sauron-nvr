"""Keep the recorder, web, LG and iPhone clients on one release."""
import argparse
import hashlib
import io
import json
import re
import shutil
import subprocess
import tarfile
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TV = ROOT / "tv-webos"
APP = "com.sauron.nvr.tv"
SEMVER = r"\d+\.\d+\.\d+"
# Each pattern captures just the version, preserving local whitespace and CRLF.
TARGETS = [
    ("server/internal/api/server.go", r'const ServerVersion = "v(%s)"', 1),
    ("web/app.js", r'const APP_VERSION = "v(%s)"', 1),
    ("web/index.html", r'(?:\?v=|Sauron NVR v|>v)(%s)', 7),
    ("tv-webos/appinfo.json", r'"version"\s*:\s*"(%s)"', 1),
    ("tv-webos/index.html", r'\?v=(%s)', 4),
    ("tv-webos/tv-app.js", r'var TV_APP_VERSION = "v(%s)"', 1),
    ("ios/Version.xcconfig", r'(?m)^MARKETING_VERSION\s*=\s*(%s)\s*$', 1),
]
README_PATTERNS = [
    (r'alt="v(%s)"', 1),
    (r'badge/release-v(%s)-', 1),
    (r'com\.sauron\.nvr\.tv_(%s)_all\.ipk', 3),
]


def prepare_version_edits(target=None):
    """Validate all version targets before mutating any files on disk."""
    edits = {}
    current = None
    for filename, pattern, expected in TARGETS:
        path = ROOT / filename
        data = path.read_bytes().decode()
        matches = list(re.finditer(pattern % SEMVER, data))
        if len(matches) != expected:
            raise SystemExit(f"Review version fields in {filename}. Expected {expected}, found {len(matches)}.")
        if filename.endswith("server.go"):
            current = matches[0][1]
        if target is None:
            if any(m[1] != current for m in matches):
                raise SystemExit(f"{filename} must match host v{current}")
        else:
            for m in reversed(matches):
                data = data[:m.start(1)] + target + data[m.end(1):]
            edits[path] = data

    readme = ROOT / "README.md"
    if readme.exists():
        rdata = readme.read_bytes().decode()
        for pattern, expected in README_PATTERNS:
            matches = list(re.finditer(pattern % SEMVER, rdata))
            if len(matches) != expected:
                raise SystemExit(
                    f"Review version fields in README.md ({pattern}). Expected {expected}, found {len(matches)}."
                )
            if target is None and any(m[1] != current for m in matches):
                raise SystemExit(f"README.md must match host v{current}")
        if target is not None:
            rdata = rdata.replace("v" + current, "v" + target).replace(
                APP + "_" + current + "_", APP + "_" + target + "_"
            )
            edits[readme] = rdata

    return target or current, edits


def apply_edits(edits):
    for path, data in edits.items():
        path.write_bytes(data.encode())


def splash_name(version, png):
    # Bind the rendered artwork to the release and invalidate webOS's splash cache.
    digest = hashlib.sha256(version.encode() + png).hexdigest()[:12]
    return f"splash-v{version}-{digest}.png"


def render_splash(version):
    manifest = TV / "appinfo.json"
    source = manifest.read_text(encoding="utf-8")
    previous = json.loads(source)["splashBackground"]
    if not re.fullmatch(r"splash-v[0-9.]+(?:-[a-f0-9]{12})?\.png", previous):
        raise SystemExit("Review the TV splash filename before rebuilding.")
    with tempfile.TemporaryDirectory() as tmp:
        output = Path(tmp) / "splash.png"
        subprocess.run(["node", ROOT / "scripts/tv-splash.cjs", version, output], check=True)
        png = output.read_bytes()
    name = splash_name(version, png)
    (TV / name).write_bytes(png)
    manifest.write_text(source.replace(previous, name), encoding="utf-8")
    if previous != name:
        (TV / previous).unlink(missing_ok=True)


def verify_splash(version):
    name = json.loads((TV / "appinfo.json").read_bytes())["splashBackground"]
    files = list(TV.glob("splash*.png"))
    if len(files) != 1 or files[0].name != name or name != splash_name(version, files[0].read_bytes()):
        raise SystemExit(f"Missing or stale webOS splash. Rebuild with --set {version}.")


def payload(ipk):
    # webOS packages use an ar archive containing the application tarball.
    with ipk.open("rb") as f:
        if f.read(8) == b"!<arch>\n":
            while len(header := f.read(60)) == 60:
                size = int(header[48:58])
                if header[:16].rstrip(b"/ ") == b"data.tar.gz":
                    return io.BytesIO(f.read(size))
                f.seek(size + size % 2, 1)
    raise SystemExit(f"Invalid LG package {ipk.name}")


def verify_package(ipk, check_dist_dir=True):
    if not ipk.is_file():
        raise SystemExit(f"Missing {ipk.name}. Rebuild with --set and the desired release number.")
    if check_dist_dir:
        dist_ipks = sorted((TV / "dist").glob(f"{APP}_*_all.ipk"))
        if [p.name for p in dist_ipks] != [ipk.name]:
            raise SystemExit(
                f"Expected only {ipk.name} in tv-webos/dist, found {[p.name for p in dist_ipks]}."
            )
    # Compare the packaged files without extracting untrusted paths.
    expected_members = set()
    with tarfile.open(fileobj=payload(ipk), mode="r:gz") as tar:
        for path in TV.rglob("*"):
            rel = path.relative_to(TV)
            if not path.is_file() or rel.parts[0] == "dist" or path.name.startswith("."):
                continue
            member_name = f"usr/palm/applications/{APP}/{rel.as_posix()}"
            expected_members.add(member_name)
            try:
                extracted = tar.extractfile(member_name)
            except KeyError:
                extracted = None
            if extracted is None:
                raise SystemExit(f"Stale LG package. Rebuild {ipk.name} to include {rel}.")
            packaged = extracted.read()
            source = path.read_bytes()
            if path.suffix in {".js", ".json", ".html", ".css"}:
                source = source.replace(b"\r\n", b"\n")
                packaged = packaged.replace(b"\r\n", b"\n")
            if source != packaged:
                raise SystemExit(f"Stale LG package. Rebuild {ipk.name} to include {rel}.")
        prefix = f"usr/palm/applications/{APP}/"
        for m in tar.getmembers():
            if m.isfile() and m.name.startswith(prefix) and m.name not in expected_members:
                raise SystemExit(f"Unexpected extra file {m.name} in {ipk.name}. Rebuild with --set.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--set", metavar="X.Y.Z", help="update all versions and rebuild the LG IPK")
    target = parser.parse_args().set
    cli = None
    if target is not None:
        if not re.fullmatch(SEMVER, target):
            parser.error("expected X.Y.Z")
        cli = shutil.which("ares-package.cmd") or shutil.which("ares-package")
        if not cli:
            parser.error("install the webOS CLI to build the LG package")

    # Validate all targets first so failures never leave half-updated splash/manifest files.
    version, edits = prepare_version_edits(target)
    if target is not None:
        apply_edits(edits)
        render_splash(version)

    verify_splash(version)
    ipk = TV / "dist" / f"{APP}_{version}_all.ipk"
    if target is not None:
        with tempfile.TemporaryDirectory() as tmp:
            stage = Path(tmp) / "app"
            shutil.copytree(TV, stage, ignore=shutil.ignore_patterns("dist"))
            subprocess.run([cli, "--no-minify", "-o", tmp, str(stage)], check=True)
            built = Path(tmp) / ipk.name
            verify_package(built, check_dist_dir=False)
            ipk.parent.mkdir(exist_ok=True)
            for stale in ipk.parent.glob(f"{APP}_*_all.ipk"):
                if stale.name != ipk.name:
                    stale.unlink()
            shutil.copyfile(built, ipk)
    verify_package(ipk, check_dist_dir=True)
    print(f"Sauron v{version} verified across host, web client, LG app including IPK, and iPhone project.")


if __name__ == "__main__":
    main()
