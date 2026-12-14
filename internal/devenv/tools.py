"""Run with the image Python (-I -S), never a repository interpreter."""

import errno
import fcntl
import hashlib
import json
import os
import platform
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import urllib.request
import zipfile
from functools import lru_cache
from pathlib import Path

ROOT = Path(sys.argv[2])
WORKSPACE = Path.cwd()
ARCH = platform.machine()
CACHE = ROOT / "tools" / (sys.platform + "-" + ARCH + "-" + platform.libc_ver()[0])
BASE = f"{ROOT}/bin:/usr/local/bin:/usr/bin:/bin:{ROOT}/runtime/bin"
SKIP = {
    ".git",
    "node_modules",
    "vendor",
    "target",
    "dist",
    "build",
    "venv",
    "__pycache__",
    "out",
    "coverage",
    "site-packages",
}
COMMANDS = {
    "python": "python3",
    "node": "node",
    "npm": "npm",
    "pnpm": "pnpm",
    "yarn": "yarn",
    "go": "go",
    "rust": "rustc",
    "linker": "zig",
    "uv": "uv",
}
FILES = (
    ".python-version",
    "pyproject.toml",
    "uv.lock",
    "requirements.txt",
    "Pipfile",
    "poetry.lock",
    ".node-version",
    ".nvmrc",
    "package.json",
    "package-lock.json",
    "pnpm-lock.yaml",
    "yarn.lock",
    "go.work",
    "go.mod",
    "rust-toolchain.toml",
    "rust-toolchain",
    "Cargo.toml",
    "Cargo.lock",
)
MAX_PROJECTS = 24


class Failure(Exception):
    pass


def digest(text):
    return hashlib.sha256(text.encode()).hexdigest()


def version(text):
    match = re.search(r"(?<!\d)(\d{1,3})\.(\d{1,3})(?:\.(\d{1,3}))?", text)
    return tuple(int(n or 0) for n in match.groups()) if match else ()


def constraint(expr, actual):
    """Common semver and requires-python intervals. Unknown syntax fails closed."""
    if expr in ("", "*", "stable", "lts/*", "node"):
        return True
    if len(expr) > 96:
        raise Failure("constraint")
    if "||" in expr:
        return any(constraint(x.strip(), actual) for x in expr.split("||") if x.strip())
    expr = re.sub(r"([<=>^~])\s+", r"\1", expr.strip())
    parts = re.split(r"[,\s]+", expr)
    ok = True
    for part in parts:
        match = re.fullmatch(
            r"(>=|<=|==|!=|>|<|=|\^|~=?|)?[vV]?(\d{1,3}(?:\.\d{1,3}){0,2})(?:\.[xX*])?", part
        )
        if not match:
            raise Failure("constraint")
        op, number = match.groups()
        nums = tuple(map(int, number.split(".")))
        lower = nums + (0,) * (3 - len(nums))
        prefix = actual[: len(nums)] == nums
        if op == "^":
            end = next((i + 1 for i, n in enumerate(nums) if n), len(nums))
            valid = actual >= lower and actual[:end] == nums[:end]
        elif op in ("~", "~="):
            end = max(1, len(nums) - 1) if op == "~=" else min(2, len(nums))
            valid = actual >= lower and actual[:end] == nums[:end]
        else:
            valid = {
                ">": actual > lower,
                "<": actual < lower,
                ">=": actual >= lower,
                "<=": actual <= lower,
                "!=": not prefix,
            }.get(op, prefix)
        ok = ok and valid
    return ok


def matches(spec, actual):
    return bool(actual) and all(constraint(expr, actual) for expr in spec)


def field(text, key):
    # Read scalar version declarations only. No setup.py, dynamic code or plugins.
    m = re.search(r"(?m)^\s*" + re.escape(key) + r"""\s*=\s*['"]([^'"\n]+)['"]""", text)
    return m[1].strip() if m else ""


def declarations(files, template):
    tools, hints = [], []

    def add(name, constraints, source, command=""):
        rules = [r for r in constraints if r]
        if any(
            not isinstance(r, str) or len(r) > 96 or not re.fullmatch(r"[a-zA-Z0-9.*<>^,=|/!~ +_-]+", r)
            for r in rules
        ):
            rules = ["?"]
        tools.append((name, rules, source))
        if command:
            hints.append(command)

    def has(*names):
        return next((n for n in names if n in files), "")

    def line(name):
        return next(
            (
                s.split("#")[0].strip()
                for s in files.get(name, "").splitlines()
                if s.split("#")[0].strip()
            ),
            "",
        )

    py = has(".python-version", "pyproject.toml", "uv.lock", "requirements.txt", "Pipfile", "poetry.lock")
    if py:
        hint = (
            "uv sync --frozen"
            if "uv.lock" in files
            else "pip install -r requirements.txt"
            if "requirements.txt" in files
            else "poetry install"
            if "poetry.lock" in files
            else ""
        )
        add(
            "python",
            [line(".python-version"), field(files.get("pyproject.toml", ""), "requires-python")],
            ", ".join(n for n in (".python-version", "pyproject.toml") if n in files) or py,
            hint,
        )

        if "uv.lock" in files:
            add("uv", [], "uv.lock")

    node = has(
        ".node-version", ".nvmrc", "package.json", "pnpm-lock.yaml", "yarn.lock", "package-lock.json"
    )
    if node:
        try:
            pkg = json.loads(files.get("package.json", "{}"))
            engines = pkg.get("engines") or {}
            engine = str(engines.get("node") or "")
            manager = str(pkg.get("packageManager") or "")
        except (ValueError, AttributeError, RecursionError):
            engine, manager = "?", ""
        lock = has("pnpm-lock.yaml", "yarn.lock", "package-lock.json")
        pm = {"pnpm-lock.yaml": "pnpm", "yarn.lock": "yarn"}.get(lock, "npm")
        pin = ""
        if manager:
            parts = re.fullmatch(
                r"(pnpm|npm|yarn)@(\d+(?:\.\d+){0,2})(?:\+sha\d+\.[a-fA-F0-9]+)?", manager
            )
            if parts:
                name, pin = parts.groups()
                if lock and name != pm:
                    pin = "?"
                pm = name
            else:
                pin = "?"
        if sum(key in files for key in ("pnpm-lock.yaml", "yarn.lock", "package-lock.json")) > 1:
            pin = "?"
        hint = {
            "npm": "npm ci" if lock else "npm install",
            "pnpm": "pnpm install --frozen-lockfile" if lock else "pnpm install",
            "yarn": "yarn install",
        }[pm]
        add(
            "node",
            [line(".node-version"), line(".nvmrc"), engine],
            ", ".join(n for n in (".node-version", ".nvmrc", "package.json") if n in files) or node,
            hint,
        )
        if pm != "npm" or pin:
            add(pm, [pin], "package.json" if manager else lock)

    go = has("go.work", "go.mod")
    if go:
        data = files[go]
        minimum = re.search(r"(?m)^\s*go\s+([0-9.]+)\s*$", data)
        preferred = re.search(r"(?m)^\s*toolchain\s+go([^\s]+)", data)
        add(
            "go",
            [preferred[1] if preferred else "", ">=" + minimum[1] if minimum else ""],
            go,
            "go mod download",
        )

    rust = has("rust-toolchain.toml", "rust-toolchain", "Cargo.toml", "Cargo.lock")
    if rust:
        channel = field(files[rust], "channel")
        if rust == "rust-toolchain" and not channel:
            channel = line(rust)
        minimum = field(files.get("Cargo.toml", ""), "rust-version")
        add(
            "rust",
            [channel, ">=" + minimum if minimum else ""],
            rust,
            "cargo fetch --locked" if "Cargo.lock" in files else "cargo fetch",
        )

    if template and not any(name == template for name, _, _ in tools):
        add(template, [], "")
    if any(name == "rust" for name, _, _ in tools) and not shutil.which("cc", path=BASE):
        add("linker", ["0.14.1"], "Rust")
    return tools, hints


def read_files(directory):
    data = {}
    for name in FILES:
        try:
            fd = os.open(directory / name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
        except (FileNotFoundError, PermissionError):
            continue
        except OSError as e:
            if e.errno == errno.ELOOP:
                continue
            raise
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            os.close(fd)
            continue
        with os.fdopen(fd, "rb") as f:
            data[name] = (
                ""
                if name.endswith((".lock", ".yaml")) or name == "package-lock.json"
                else f.read(131072).decode("utf-8", "replace")
            )
    return data


def scan(repo, template):
    # Bounded BFS so top-level workspaces are always checked before subprojects.
    queue, found, partial = [(repo, 0)], [], False
    for directory, depth in queue:
        if directory.is_symlink() or not directory.is_dir() or directory.resolve() != directory:
            continue
        files = read_files(directory)
        tools, hints = declarations(files, template if depth == 0 else "")
        if tools:
            found.append((directory, tools, hints))
        if len(found) >= MAX_PROJECTS:
            partial = True
            break
        if depth == 3:
            continue
        children = []
        with os.scandir(directory) as entries:
            for i, entry in enumerate(entries):
                if i >= 512 or len(queue) + len(children) >= 160:
                    partial = True
                    break
                if (
                    entry.name.startswith(".")
                    or entry.name in SKIP
                    or not entry.is_dir(follow_symlinks=False)
                    or entry.name.strip() != entry.name
                    or len(str(Path(entry.path).relative_to(repo))) > 240
                    or not re.fullmatch(r"[\w .-]{1,100}", entry.name)
                ):
                    continue
                child = Path(entry.path)
                if not (child / ".git").exists():
                    children.append((child, depth + 1))
        queue.extend(sorted(children))
    return found, partial


# Installer inputs are limited to validated version numbers and these packages.
RUSTUP_SHA256 = {
    "x86_64": "20a06e644b0d9bd2fbdbfd52d42540bdde820ea7df86e92e533c073da0cdd43c",
    "aarch64": "e3853c5a252fca15252d07cb23a1bdd9377a8c6f3efa01531109281ae47f841c",
}


def run(args, cwd="/", extra=None, timeout=180):
    env = {
        k: v
        for k, v in os.environ.items()
        if k.lower() in ("http_proxy", "https_proxy", "no_proxy", "all_proxy")
    }
    env.update(PATH=BASE, HOME=str(cwd), LC_ALL="C.UTF-8", CI="1")
    env.update(extra or {})
    try:
        p = subprocess.run(
            args,
            check=False,
            cwd=cwd,
            env=env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=timeout,
        )
    except subprocess.TimeoutExpired:
        raise Failure("timeout")
    if p.returncode:
        raise Failure("download")
    return p.stdout.decode("utf-8", "replace")[:4096].strip()


@lru_cache(maxsize=256)
def probe(name, binary, node=None):
    if not binary or not os.access(binary, os.X_OK):
        return ()
    try:
        # Avoid a rustup shim initiating a toolchain update during inspection.
        if Path(binary).resolve().name in ("rustup", "corepack") or "corepack" in str(
            Path(binary).resolve()
        ):
            return ()
        return version(
            run(
                [str(binary), "version" if name in ("go", "linker") else "--version"],
                extra={
                    "PATH": f"{node}:{BASE}" if node else BASE,
                    "GOTOOLCHAIN": "local",
                    "npm_config_offline": "true",
                    "COREPACK_ENABLE_NETWORK": "0",
                },
                timeout=4,
            )
        )
    except (Failure, OSError):
        return ()


def target(name, rules):
    if name == "uv":
        return "0.13.15"
    if name == "rust" and rules and re.fullmatch(r"(nightly|beta)(-\d{4}-\d{2}-\d{2})?", rules[0]):
        return rules[0]
    if name == "rust" and not any(re.match(r"^[v=]*\d", r) for r in rules):
        for rule in rules:
            constraint(rule, (1, 90, 0))
        return "stable"
    # Pick a compatible line, leaving patch resolution to the distribution.
    # Exact versions and explicit lower bounds are considered first.
    candidates = []
    for rule in rules:
        for m in re.finditer(r"(?<![\d.])(\d{1,3}(?:\.\d{1,3}){0,2})", rule):
            nums = tuple(map(int, m[1].split(".")))
            if len(nums) == 3 and re.fullmatch(r"[v=]*" + re.escape(m[1]), rule):
                candidates.insert(0, (nums, 3))
    defaults = {
        "node": [22, 24, 20, 18, 16, 25, 26],
        "pnpm": [10, 9, 8],
        "yarn": [1, 4],
        "npm": [10, 11, 9],
    }
    if name == "python":
        candidates += [((3, m, 0), 2) for m in (12, 13, 11, 10, 14, 9, 8)]
    elif name == "go":
        for r in rules:
            if re.fullmatch(r">=1\.\d+(\.\d+)?", r):
                candidates.append((version(r), 2))
        candidates += [((1, m, 0), 2) for m in range(26, 17, -1)]
    else:
        candidates += [((m, 0, 0), 1) for m in defaults.get(name, [])]
    for rule in rules:
        for text in re.findall(r"\d{1,3}(?:\.\d{1,3}){0,2}", rule):
            nums = tuple(map(int, text.split(".")))
            v = nums + (0,) * (3 - len(nums))
            candidates.extend([(v, len(nums)), ((v[0], v[1], v[2] + 1), 3), ((v[0] + 1, 0, 0), 1)])
    for v, length in candidates:
        if matches(rules, v):
            return ".".join(map(str, v[:length]))
    raise Failure("conflict")


def download(url, dest, expected):
    if not re.fullmatch("[0-9a-f]{64}", expected):
        raise Failure("checksum")
    run(
        [
            "curl",
            "-q",
            "--proto",
            "=https",
            "--proto-redir",
            "=https",
            "-fsSL",
            "--max-redirs",
            "4",
            "--connect-timeout",
            "8",
            "--max-time",
            "240",
            "--speed-limit",
            "1024",
            "--speed-time",
            "15",
            "--max-filesize",
            "536870912",
            "-o",
            str(dest),
            url,
        ],
        timeout=250,
    )
    sha = hashlib.sha256()
    with dest.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            sha.update(chunk)
    if sha.hexdigest() != expected:
        raise Failure("checksum")


def fetch(url):
    with urllib.request.urlopen(url, timeout=12) as res:
        if not res.geturl().startswith("https://"):
            raise Failure("download")
        return res.read(16 << 20)


def install_go(tmp, requested, rules, cn):
    arch = {"x86_64": "amd64", "aarch64": "arm64"}[ARCH]
    catalog = "https://golang.google.cn" if cn else "https://go.dev"
    # Checksums come from the official Go index even when using a mirror.
    data = json.loads(fetch(catalog + "/dl/?mode=json&include=all"))
    releases = []
    for entry in data:
        name = entry.get("version", "")
        if not re.fullmatch(r"go1\.\d+(?:\.\d+)?", name) or not matches(rules, version(name)):
            continue
        if not constraint(requested, version(name)):
            continue
        filename = name + ".linux-" + arch + ".tar.gz"
        for item in entry["files"]:
            if item.get("filename") == filename:
                releases.append((version(name), filename, item["sha256"]))
    if not releases:
        raise Failure("unavailable")
    _, filename, checksum = max(releases)
    base = "https://mirrors.aliyun.com/golang/" if cn else "https://go.dev/dl/"
    archive = tmp / "go.tar.gz"
    download(base + filename, archive, checksum)
    run(["tar", "-xzf", archive, "-C", tmp, "--no-same-owner"])
    archive.unlink()
    return tmp / "go/bin"


def install_node(tmp, name, requested, rules, cn, node):
    if name == "node":
        arch = {"x86_64": "x64", "aarch64": "arm64"}[ARCH]
        base = "https://cdn.npmmirror.com/binaries/node/" if cn else "https://nodejs.org/dist/"
        catalog = json.loads(fetch(base + "index.json"))
        versions = [
            version(entry["version"])
            for entry in catalog
            if re.fullmatch(r"v\d+\.\d+\.\d+", entry["version"])
            and matches([requested] + rules, version(entry["version"]))
        ]
        if not versions:
            raise Failure("unavailable")
        tag = "v" + ".".join(map(str, max(versions)))
        filename = "node-" + tag + "-linux-" + arch + ".tar.gz"
        lines = fetch("https://nodejs.org/dist/" + tag + "/SHASUMS256.txt").decode().splitlines()
        checksum = next(row.split()[0] for row in lines if row.split()[1:] == [filename])
        archive = tmp / "node.tar.gz"
        download(base + tag + "/" + filename, archive, checksum)
        run(["tar", "-xzf", archive, "-C", tmp, "--no-same-owner", "--strip-components=1"])
        archive.unlink()
        return tmp / "bin"
    if not node:
        raise Failure("node")
    package = name
    if name == "yarn" and requested.split(".")[0] != "1":
        package = "@yarnpkg/cli-dist"
    registry = "https://registry.npmmirror.com" if cn else "https://registry.npmjs.org"
    run(
        [
            "npm",
            "install",
            "--prefix",
            tmp,
            "--ignore-scripts",
            "--no-save",
            "--no-audit",
            "--no-fund",
            "--no-package-lock",
            "--fetch-retries=1",
            "--fetch-timeout=30000",
            "--registry",
            registry,
            package + "@" + requested,
        ],
        tmp,
        {
            "NPM_CONFIG_USERCONFIG": "/dev/null",
            "NPM_CONFIG_CACHE": str(ROOT / "npm-cache"),
            "PATH": f"{node}:{BASE}",
        },
    )
    return tmp / "node_modules/.bin"


# Pinned uv 0.13.15 wheels published on PyPI, also available via TUNA.
UV_WHEELS = {
    "x86_64": (
        "3c/02/3b4eb5ec9e7fa1dc7d195a09e46dbc828ba671f728d7fe257ae6ec77c7b5/uv-0.13.15-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl",
        "58264a947daa2a6da71cd7d63542c0cb3369e70aec905fa13d936d7c67c93b28",
    ),
    "aarch64": (
        "eb/ef/2ebbe782b2304724c8b3db79e7913fec08700491b8b5367c8eb36055b763/uv-0.13.15-py3-none-manylinux2014_aarch64.manylinux_2_17_aarch64.musllinux_1_1_aarch64.whl",
        "90cdd39dec3db716a6cfcc3b90747c380c47ec5b5996f3c68df472f58ec34e77",
    ),
}


def ensure_uv(tmp, cn):
    if not shutil.which("uv", path=BASE):
        path, checksum = UV_WHEELS[ARCH]
        host = "pypi.tuna.tsinghua.edu.cn" if cn else "files.pythonhosted.org"
        download("https://" + host + "/packages/" + path, tmp / "uv.whl", checksum)
        with zipfile.ZipFile(tmp / "uv.whl") as wheel:
            (tmp / "uv").write_bytes(wheel.read("uv-0.13.15.data/scripts/uv"))
        (ROOT / "bin").mkdir(exist_ok=True)
        (tmp / "uv").chmod(0o700)
        (tmp / "uv").replace(ROOT / "bin/uv")
    return Path(shutil.which("uv", path=BASE)).parent


def install_python(tmp, requested, cn):
    ensure_uv(tmp, cn)
    env = {
        "UV_PYTHON_INSTALL_DIR": str(CACHE / "interpreters"),
        "UV_HTTP_RETRIES": "1",
        "UV_HTTP_CONNECT_TIMEOUT": "8",
        "UV_CACHE_DIR": str(ROOT / "uv-cache"),
    }
    if cn:
        env["UV_PYTHON_INSTALL_MIRROR"] = (
            "https://gh-proxy.com/https://github.com/astral-sh/python-build-standalone/releases/download"
        )
    run(["uv", "python", "install", "--no-config", "--no-bin", requested], tmp, env)
    exe = run(
        ["uv", "python", "find", "--managed-python", "--no-config", "--offline", requested], tmp, env
    )
    return Path(exe).parent


# Minimal images lack cc and libc development files. Use Zig's self-contained
# GNU target driver only for Rust projects that need a native linker.
ZIG_WHEELS = {
    "x86_64": (
        "9d/ef/494f128ea7ec3345850bbd75d2cb7b987006fb5601c37543e8fa83e5e3d4/ziglang-0.14.1-py3-none-manylinux_2_12_x86_64.manylinux2010_x86_64.musllinux_1_1_x86_64.whl",
        "6eb9d4d759b292c83810dbee2e9e8e3fbfbf01d864e6e9811bae711fd74e1c2f",
    ),
    "aarch64": (
        "94/84/2ca431d4f7984a260b5115a5ab130c1459d0b0ed08c5ae7d4093e52cb4a3/ziglang-0.14.1-py3-none-manylinux_2_17_aarch64.manylinux2014_aarch64.musllinux_1_1_aarch64.whl",
        "7994b27f3cbfcedea43f9b7552e38b45857bdf0e9a45065474092dd74e7048cf",
    ),
}


def install_linker(tmp, cn):
    path, checksum = ZIG_WHEELS[ARCH]
    host = "pypi.tuna.tsinghua.edu.cn" if cn else "files.pythonhosted.org"
    download("https://" + host + "/packages/" + path, tmp / "zig.whl", checksum)
    with zipfile.ZipFile(tmp / "zig.whl") as wheel:
        wheel.extractall(tmp)
    (tmp / "zig.whl").unlink()
    folder = tmp / "ziglang"
    (folder / "zig").chmod(0o700)
    (folder / "cc").write_text(
        '#!/bin/sh\nexec "$(dirname "$0")/zig" cc -target ' + ARCH + '-linux-gnu "$@"\n'
    )
    (folder / "cc").chmod(0o700)
    return folder


def install_rust(tmp, requested, cn):
    base = "https://rsproxy.cn" if cn else "https://static.rust-lang.org"
    installer = tmp / "rustup-init"
    url = base + "/rustup/archive/1.28.2/" + ARCH + "-unknown-linux-gnu/rustup-init"
    download(url, installer, RUSTUP_SHA256[ARCH])
    installer.chmod(0o700)
    env = {
        "RUSTUP_DIST_SERVER": base,
        "RUSTUP_HOME": str(tmp / "rustup"),
        "CARGO_HOME": str(tmp / "cargo"),
        "RUSTUP_INIT_SKIP_PATH_CHECK": "yes",
    }
    run(
        [installer, "-y", "--no-modify-path", "--profile", "minimal", "--default-toolchain", requested],
        tmp,
        env,
        timeout=300,
    )
    installer.unlink()
    return next((tmp / "rustup/toolchains").glob("*/bin"))


def install(name, requested, rules, mirror, node):
    if ARCH not in RUSTUP_SHA256 or sys.platform != "linux":
        raise Failure("platform")
    if shutil.disk_usage(ROOT).free < (1024 if name == "rust" else 300) * 1024**2:
        raise Failure("space")
    error = "download"
    for cn in [True, False] if mirror == "cn" else [False]:
        try:
            with tempfile.TemporaryDirectory(dir=CACHE) as td:
                tmp = Path(td)
                if name == "go":
                    binary = install_go(tmp, requested, rules, cn)
                elif name == "python":
                    binary = install_python(tmp, requested, cn)
                elif name == "uv":
                    binary = ensure_uv(tmp, cn)
                elif name == "linker":
                    binary = install_linker(tmp, cn)
                elif name == "rust":
                    binary = install_rust(tmp, requested, cn)
                else:
                    binary = install_node(tmp, name, requested, rules, cn, node)
                actual = probe(name, binary / COMMANDS[name], node)
                if not actual or not compatible(name, rules, requested, actual, requested):
                    raise Failure("version")
                slot = CACHE / (name + "-" + requested)
                if binary.is_relative_to(tmp):
                    rel = binary.relative_to(tmp)
                    # Keep the temp directory manager from removing the published tree.
                    dest = CACHE / (name + "-" + requested + "-" + td.split("/")[-1])
                    tmp.rename(dest)
                    binary = dest / rel
                replace_link(binary, slot)
                return binary.resolve(), actual
        except Failure as e:
            if str(e) in ("platform", "space"):
                raise
            error = str(e)
        except (OSError, KeyError, ValueError, StopIteration):
            error = "download"
    raise Failure(error)


def compatible(name, rules, requested, actual, cached):
    if name == "rust" and requested.startswith(("nightly", "beta")):
        return requested == cached and matches(rules[1:], actual)
    return matches(rules, actual)


def replace_link(target, link):
    staged = link.with_name("." + link.name + ".new")
    staged.unlink(missing_ok=True)
    staged.symlink_to(target)
    staged.replace(link)


def locate(name, rules, requested, system, node):
    if name not in system:
        cmd = shutil.which(COMMANDS[name], path=BASE) if name != "linker" else None
        system[name] = (Path(cmd).parent if cmd else None, probe(name, cmd))
    binary, actual = system[name]
    if actual and compatible(name, rules, requested, actual, ""):
        return binary, actual, True
    for link in sorted(CACHE.glob(name + "-*"), reverse=True):
        if not link.is_symlink():
            continue
        if not link.resolve().is_relative_to(CACHE) or not link.is_dir():
            continue
        actual = probe(name, link / COMMANDS[name], node)
        if actual and compatible(name, rules, requested, actual, link.name[len(name) + 1 :]):
            return link.resolve(), actual, False
    return None, (), False


def make_venv(directory, binary):
    if (directory / "bin/python").is_file():
        return
    if shutil.which("uv", path=BASE):
        run(
            ["uv", "venv", "--offline", "--no-config", "--python", binary / "python3", directory],
            ROOT,
            {"UV_CACHE_DIR": str(ROOT / "uv-cache")},
            timeout=30,
        )
    else:
        run([binary / "python3", "-I", "-m", "venv", directory], ROOT, timeout=30)


def activate(directory, resolved, mirror, shim):
    project = digest(str(directory))
    scope = ROOT / "projects" / project
    scope.parent.mkdir(exist_ok=True)
    # Never evaluate an environment script from the repository. The immutable
    # collection of bin links is made visible in one rename after verification.
    identity = digest(str([(n, str(b), v) for n, b, v, _ in resolved]) + mirror)
    base = ROOT / "versions" / project
    base.mkdir(parents=True, exist_ok=True)
    dest = base / identity
    if not dest.exists():
        with tempfile.TemporaryDirectory(dir=base) as new:
            folder = Path(new)
            for name, binary, ver, system in resolved:
                if name == "python":
                    venv = base / ("venv-" + digest(str((str(binary), ver))))
                    make_venv(venv, binary)
                    binary = venv / "bin"
                elif system:
                    # Don't put the entire /usr/bin before a managed Node.
                    (folder / (name + ".system")).touch()
                    continue
                (folder / name).symlink_to(binary)
            (folder / mirror).touch()
            folder.rename(dest)
    if mirror == "cn" and any(n == "rust" for n, _, _, _ in resolved):
        cargo = ROOT / "cargo-cn"
        cargo.mkdir(exist_ok=True)
        config = cargo / "config.toml"
        if not config.exists():
            config.write_text(
                '[source.crates-io]\nreplace-with = "rsproxy"\n[source.rsproxy]\nregistry = "sparse+https://rsproxy.cn/index/"\n'
            )
    shims = ROOT / "shims"
    shims.mkdir(exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=ROOT, mode="w", delete=False) as f:
        f.write(shim)
    script = Path(f.name)
    script.chmod(0o700)
    script.replace(ROOT / "dispatch")
    commands = {
        "python": ["python", "python3", "pip", "pip3"],
        "node": ["node", "npm", "npx"],
        "go": ["go", "gofmt"],
        "rust": ["rustc", "rustdoc", "cargo"],
        "linker": [],
    }
    if shutil.which("uv", path=BASE):
        commands["python"].append("uv")
    for name, _, _, _ in resolved:
        for cmd in commands.get(name, [name]):
            replace_link("../dispatch", shims / cmd)
    replace_link(dest, scope)


def inspect_project(directory, declarations, hints, repo, req, selected, system):
    path = str(directory.relative_to(repo))
    project = {"path": path, "tools": [], "dependencies": hints}
    resolved = []
    scope = ROOT / "projects" / digest(str(directory))
    # Resolve every constraint before starting any downloads for this project.
    targets = {}
    failures = {}
    for name, rules, _ in declarations:
        try:
            targets[name] = target(name, rules)
        except Failure as error:
            failures[name] = str(error)
    prepare = path in selected and not failures
    node = None
    for name, rules, source in declarations:
        tool = {"id": name, "required": " & ".join(rules) or "*", "source": source, "status": "missing"}
        project["tools"].append(tool)
        try:
            if name in failures:
                raise Failure(failures[name])
            requested = targets[name]
            binary, actual, builtin = locate(name, rules, requested, system, node)
            if not rules and not binary:
                tool["required"] = requested
            if not binary and prepare:
                if req["offline"]:
                    raise Failure("offline")
                binary, actual = install(name, requested, rules, req["mirror"], node)
            if binary:
                if name == "node":
                    node = binary
                tool["version"] = ".".join(map(str, actual))
                active = (scope / name).is_dir()
                if name == "python":
                    active = active and probe("python", scope / name / "python3") == actual
                elif not builtin:
                    active = active and (scope / name).resolve() == binary
                if builtin and name != "python":
                    active = not (scope / name).is_dir() and (
                        scope.is_dir() or (not req["offline"] and req["mirror"] == "official")
                    )
                if (
                    scope.is_dir()
                    and not (scope / ("offline" if req["offline"] else req["mirror"])).is_file()
                ):
                    active = False
                tool["status"] = "ready" if active else "cached"
                resolved.append((name, binary, actual, builtin))
        except Failure as e:
            tool["error"] = str(e)
            tool["status"] = "conflict" if str(e) in ("constraint", "conflict") else "missing"
    if prepare and len(resolved) == len(declarations):
        activate(directory, resolved, "offline" if req["offline"] else req["mirror"], req["shim"])
        for tool in project["tools"]:
            tool["status"] = "ready"
    return project


def main(req):
    repo = WORKSPACE / req["repository"]
    if not repo.is_dir() or repo.resolve() != repo or not repo.is_relative_to(WORKSPACE):
        raise Failure("path")
    if not (repo / ".git").is_dir() or (repo / ".git").is_symlink():
        raise Failure("path")
    found, partial = scan(repo, req.get("template", ""))
    revision = digest(str(found))
    selected = set()
    lock = None
    if req["prepare"]:
        selected = set(req["projects"])
        if req.get("revision") != revision or not selected.issubset(
            {str(p.relative_to(repo)) for p, _, _ in found}
        ):
            raise Failure("changed")
        os.umask(0o077)
        CACHE.mkdir(parents=True, exist_ok=True)
        lock = (ROOT / "lock").open("a")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            lock.close()
            raise Failure("busy")
    system = {}
    try:
        projects = [inspect_project(p, d, h, repo, req, selected, system) for p, d, h in found]
    finally:
        if lock:
            lock.close()
    return {
        "projects": projects,
        "partial": partial,
        "revision": revision,
        "freeMB": shutil.disk_usage(ROOT if ROOT.is_dir() else WORKSPACE).free // (1024**2),
    }


if __name__ == "__main__":
    try:
        result = main(json.loads(sys.argv[1]))
    except Failure as error:
        result = {"error": str(error)}
    except OSError as error:
        result = {"error": "space" if error.errno == errno.ENOSPC else "storage"}
    print(json.dumps(result, ensure_ascii=True))
