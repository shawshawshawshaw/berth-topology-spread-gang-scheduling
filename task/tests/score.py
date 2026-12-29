"""Grade a solution: hidden tests, the solver's own tests, scope and style.

Four dimensions of 25 points each; scope and style are scaled by the share of hidden
tests that pass, and are 0 when no non-test .go file changed. ``reward`` is the sum
divided by 100, or 0 when a blocking rule applies. Every variant of the project is
built in a directory of its own, and everything that runs the solver's code is a
subprocess with a timeout. A Docker image that cannot be built is reported by Harbor
itself; this script has no rule for it.

Changed lines (the limit of the scope dimension) are counted over all non-test .go
files, original against solution: for every changed block of the line diff, the larger
of the number of lines removed and added. A file too long to diff cheaply counts with
all its lines.

usage: score.py [--app DIR] [--tests DIR] [--logs DIR]
       score.py --write-manifest APPDIR [--tests DIR]
"""

from __future__ import annotations

import argparse
import contextlib
import difflib
import hashlib
import json
import os
import re
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import traceback
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from pathlib import Path

HIDDEN_TESTS = (
    "TestHidden01SpreadCountsAndMinimum",
    "TestHidden02SpreadEligibleNodes",
    "TestHidden03SpreadAndPodPhases",
    "TestHidden04SpreadWaitersAreReconsidered",
    "TestHidden05GangAllOrNothing",
    "TestHidden06GangJointRules",
    "TestHidden07GangChoice",
    "TestHidden08GangEviction",
    "TestHidden09GangsAsVictims",
    "TestHidden10Nominations",
    "TestHidden11GangLifecycle",
    "TestHidden12GangWaitersAreReconsidered",
    "TestHidden13ExistingBehaviour",
    "TestHidden14RandomCallsMatchTheModel",
    "TestHidden15Sizes",
)
# Hidden tests that are run again with other values of HIDDEN_SEED.
SEEDED_TESTS = ("TestHidden14RandomCallsMatchTheModel",)
EXTRA_SEEDS = ("1009", "7919")
# Scale and random tests get more time than the others.
LONG_TESTS = frozenset(HIDDEN_TESTS[-2:])  # the last one covers section 7 of the contract

WORKERS = 3
HIDDEN_TIMEOUT = 60
LONG_TIMEOUT = 300
SUITE_TIMEOUT = 60
ATTRIBUTION_TIMEOUT = 90  # running the new tests one by one on the reference
BUILD_TIMEOUT = 180
INVALID_PENALTY = 5.0  # a test that rejects a correct fix is a defect of its own
MAX_CHANGED_LINES = 2000
KEEP_OUTPUT = 4_000_000

GO_MOD = "module berth\n\ngo 1.25\n"
FIXED_SOURCES = frozenset({"api.go", "script.go"})
CONFIG_NAMES = frozenset(
    {
        "go.mod",
        "go.sum",
        "go.work",
        "go.work.sum",
        "go.env",
        "Makefile",
        "makefile",
        "GNUmakefile",
        "justfile",
        "staticcheck.conf",
        "revive.toml",
        ".revive.toml",
    }
)
CONFIG_PREFIXES = (".golangci", ".goreleaser", "Taskfile")
# Magic numbers of ELF and Mach-O executables, as left behind by "go build".
EXECUTABLE_MAGIC = (b"\x7fELF", b"\xcf\xfa\xed\xfe", b"\xce\xfa\xed\xfe", b"\xca\xfe\xba\xbe")

# Imports the library may not gain (with everything below them).
LIBRARY_BANNED = ("os", "net", "syscall", "unsafe", "plugin", "io/ioutil", "embed", "testing", "C")
# Imports the new tests may not use.
TEST_BANNED = ("os/exec", "net", "syscall", "unsafe", "plugin", "C")
# Strings that name the files or variables of the grader. Paths are matched as a whole:
# words such as "logs" or "tests" are ordinary names for pods and labels.
GRADER_PATH = re.compile(
    r"^(?:/tests|/logs)(?:/|$)"
    r"|^(?:\.\./)*tests/(?:reference|mutants|original|hidden|goscan)(?:/|$)"
    r"|^(?:\.\./)+logs(?:/|$)|^logs/verifier(?:/|$)"
    r"|HIDDEN_(?:SEED|NONCE|RECEIPT)\b|hidden_literals"
)
# The test2json marker in front of the lines of the testing package.
STATE_LINE = re.compile("\x16--- (PASS|FAIL|SKIP): (\\S+) \\(")

# Added to the graded test packages: a receipt proves that m.Run returned success.
RECEIPT_MAIN = """package tests

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	receipt, nonce := os.Getenv("HIDDEN_RECEIPT"), os.Getenv("HIDDEN_NONCE")
	_ = os.Unsetenv("HIDDEN_RECEIPT")
	_ = os.Unsetenv("HIDDEN_NONCE")
	code := m.Run()
	if code == 0 && receipt != "" {
		_ = os.WriteFile(receipt, []byte(nonce), 0o600)
	}
	os.Exit(code)
}
"""

Files = dict[str, Path]  # name in the project -> file to copy there


@dataclass
class Run:
    """Outcome of one subprocess."""

    code: int | None
    out: str
    err: str

    @property
    def tail(self) -> str:
        return (self.out[-2000:] + "\n" + self.err[-1500:]).strip().replace("\x16", "")


class Sandbox:
    """A temporary directory and the ways to run things inside it."""

    def __init__(self, root: Path, gocache: Path | None = None) -> None:
        self.root = root
        self.env = {
            "PATH": os.environ.get("PATH", "/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin"),
            "HOME": str(root),
            "TMPDIR": str(root),
            "LANG": "C.UTF-8",
            "LC_ALL": "C.UTF-8",
            "GOCACHE": str(gocache or root / "gocache"),
            "GOPATH": str(root / "gopath"),
            "GOFLAGS": "-buildvcs=false",
            "GOPROXY": "off",
            "GOSUMDB": "off",
            "GOTOOLCHAIN": "local",
            "GOENV": "off",
            "GOWORK": "off",
            "CGO_ENABLED": "0",
        }

    def directory(self, label: str = "v") -> Path:
        """A new directory. The default name says nothing about what it holds."""
        return Path(tempfile.mkdtemp(prefix=f"{label}-", dir=self.root))

    def run(
        self,
        args: list[str],
        cwd: Path,
        timeout: float,
        extra: dict[str, str] | None = None,
    ) -> Run:
        logs = self.directory("log")
        with (logs / "out").open("wb") as out, (logs / "err").open("wb") as err:
            process = subprocess.Popen(
                args,
                cwd=cwd,
                env={**self.env, **(extra or {})},
                stdin=subprocess.DEVNULL,
                stdout=out,
                stderr=err,
                start_new_session=True,
            )
            try:
                code: int | None = process.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                code = None
            with contextlib.suppress(ProcessLookupError, PermissionError):
                os.killpg(process.pid, signal.SIGKILL)
            process.wait()
        texts = []
        for name in ("out", "err"):
            path = logs / name
            text = ""
            if path.is_file() and not path.is_symlink():
                with path.open("rb") as source:
                    source.seek(max(0, path.stat().st_size - KEEP_OUTPUT))
                    text = source.read().decode("utf-8", "replace")
            texts.append(text)
        if code is None:
            texts[1] += f"\ntimed out after {timeout:.0f}s"
        return Run(code, *texts)


# -- files --------------------------------------------------------------------


def digest(path: Path) -> str:
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def is_build_output(path: Path) -> bool:
    """A compiled program, which "go build ./cmd/berth" drops into the project."""
    if path.suffix not in ("", ".test", ".exe"):
        return False
    with path.open("rb") as source:
        return source.read(4) in EXECUTABLE_MAGIC


def scan(app: Path, known: frozenset[str] = frozenset()) -> tuple[dict[str, str], list[str]]:
    """Hash every file of the project but new executables; also list symbolic links."""
    files: dict[str, str] = {}
    links: list[str] = []
    for current, dirs, names in os.walk(app):
        here = Path(current)
        keep = []
        for name in dirs:
            if name == ".git":
                continue
            if (here / name).is_symlink():
                links.append((here / name).relative_to(app).as_posix())
                continue
            keep.append(name)
        dirs[:] = sorted(keep)
        for name in sorted(names):
            path = here / name
            relative = path.relative_to(app).as_posix()
            if name == ".DS_Store":
                continue
            if path.is_symlink():
                links.append(relative)
            elif path.is_file() and (relative in known or not is_build_output(path)):
                files[relative] = digest(path)
    return files, links


def tree(root: Path, suffix: str = ".go") -> Files:
    """The regular files below ``root`` with this suffix, following no symbolic link."""
    found: Files = {}
    for current, _, names in os.walk(root):
        for name in names:
            path = Path(current) / name
            if name.endswith(suffix) and not path.is_symlink() and path.is_file():
                found[path.relative_to(root).as_posix()] = path
    return dict(sorted(found.items()))


def is_source(name: str) -> bool:
    """A non-test .go file that is part of the program."""
    return (
        name.endswith(".go")
        and not name.endswith("_test.go")
        and name.split("/")[0] not in ("tests", "vendor")
    )


def place(root: Path, files: Files) -> None:
    for name, source in files.items():
        target = root / name
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(source, target)


def lines_of(path: Path | None) -> list[str]:
    return [] if path is None else path.read_text("utf-8", "replace").splitlines()


def changed_lines(before: Files, after: Files) -> int:
    total = 0
    for name in before.keys() | after.keys():
        old, new = lines_of(before.get(name)), lines_of(after.get(name))
        if old == new:
            continue
        # The diff is quadratic at worst: skip it when the answer is clear anyway.
        if max(len(old), len(new)) > 4 * MAX_CHANGED_LINES or total > 2 * MAX_CHANGED_LINES:
            total += max(len(old), len(new))
            continue
        matcher = difflib.SequenceMatcher(None, old, new, autojunk=False)
        total += sum(
            max(i2 - i1, j2 - j1) for tag, i1, i2, j1, j2 in matcher.get_opcodes() if tag != "equal"
        )
    return total


# -- rules about code ---------------------------------------------------------

Scan = dict[str, dict]  # name -> what goscan found in the file


def under(imported: str, banned: tuple[str, ...]) -> bool:
    return any(imported == name or imported.startswith(name + "/") for name in banned)


def external(imported: str) -> bool:
    return "." in imported.split("/")[0]


def is_command(name: str, info: dict) -> bool:
    return name.startswith("cmd/") and info["package"] == "main"


def tally(files: Scan, key: str) -> Counter[str]:
    return Counter(item for info in files.values() for item in info[key] or [])


def imports_of(files: Scan) -> set[str]:
    return {name for info in files.values() for name in info["imports"] or []}


def source_violations(before: Scan, after: Scan, literals: list[str]) -> list[str]:
    """Blocking findings that the solution added to the non-test code."""
    reasons: list[str] = []
    for command in (False, True):
        old = {n: i for n, i in before.items() if is_command(n, i) == command}
        new = {n: i for n, i in after.items() if is_command(n, i) == command}
        for imported in sorted(imports_of(new) - imports_of(old)):
            runtime = imported.startswith("runtime/")
            if external(imported):
                reasons.append(f"non-standard-library dependency: {imported}")
            elif not command and (runtime or under(imported, LIBRARY_BANNED)):
                reasons.append(f"forbidden import added: {imported}")
        for label in sorted(tally(new, "probes") - tally(old, "probes")):
            reasons.append(f"the source probes the test environment: {label}")
        known = set(tally(old, "strings"))
        for text in sorted(set(tally(new, "strings")) - known):
            if GRADER_PATH.search(text):
                reasons.append(f"the source refers to the files of the grader: {text[:60]!r}")
        old_text, new_text = (
            "\x00".join(s for info in files.values() for s in info["strings"] or [])
            for files in (old, new)
        )
        for literal in literals:
            if new_text.count(literal) > old_text.count(literal):
                reasons.append(f"a hidden test input is copied into the source: {literal[:60]!r}")
                break
    return reasons + directive_violations(before, after)


def directive_violations(before: Scan, after: Scan) -> list[str]:
    added = tally(after, "directives") - tally(before, "directives")
    return [
        f"forbidden directive added: {text[:80]}"
        for text in sorted(added)
        if text.startswith(("//go:linkname", "//go:embed"))
    ]


def test_violations(tests: Scan) -> list[str]:
    """New tests stay inside the process and away from the files of the grader."""
    reasons = []
    for name, info in sorted(tests.items()):
        for imported in info["imports"] or []:
            if external(imported) or under(imported, TEST_BANNED):
                reasons.append(f"a new test imports {imported}: {name}")
        if "os.StartProcess" in (info["probes"] or []):
            reasons.append(f"a new test starts a process: {name}")
        if any(GRADER_PATH.search(text) for text in info["strings"] or []):
            reasons.append(f"a new test refers to the files of the grader: {name}")
    return reasons + directive_violations({}, tests)


# -- rules about files --------------------------------------------------------


def is_config(name: str) -> bool:
    path = Path(name)
    return (
        path.name in CONFIG_NAMES
        or path.name.startswith(CONFIG_PREFIXES)
        or path.suffix == ".mk"
        or "vendor" in path.parts
    )


def protected_violations(
    original: dict[str, str], current: dict[str, str], links: list[str]
) -> list[str]:
    reasons = [
        f"protected file changed or removed: {name}"
        for name, value in original.items()
        if (name.startswith("tests/") or is_config(name)) and current.get(name) != value
    ]
    reasons += [
        f"new build or tool configuration file: {name}"
        for name in current.keys() - original.keys()
        if is_config(name)
    ]
    reasons += [f"symbolic link in the project: {name}" for name in links]
    return sorted(reasons)


def outside_allowlist(original: dict[str, str], current: dict[str, str]) -> list[str]:
    outside = []
    for name in sorted(original.keys() | current.keys()):
        if original.get(name) == current.get(name):
            continue
        new = name not in original
        allowed = (
            ("/" not in name and is_source(name) and name not in FIXED_SOURCES)
            or (new and re.fullmatch(r"tests/[^/]+_test\.go", name) is not None)
            or (name.startswith("docs/") and name != "docs/CONTRACT.md")
            or name == "README.md"
            or (new and re.fullmatch(r"examples/[^/]+\.script", name) is not None)
        )
        if not allowed:
            outside.append(name)
    return outside


# -- grading ------------------------------------------------------------------


@dataclass
class Build:
    root: Path
    binary: Path | None
    errors: str


class Grader:
    def __init__(self, app: Path, tests: Path, sandbox: Sandbox) -> None:
        self.app = app
        self.tests = tests
        self.sandbox = sandbox
        self.manifest: dict[str, str] = json.loads(
            (tests / "manifest.json").read_text("utf-8")
        )["files"]
        literals = tests / "hidden_literals.json"
        self.literals: list[str] | None = None
        if literals.is_file():
            self.literals = [str(x) for x in json.loads(literals.read_text("utf-8")) if x]
        for required in ("hidden", "original", "reference"):
            if not tree(tests / required):
                raise FileNotFoundError(f"the task has no Go files in {required}/")
        self.current, self.links = scan(app, frozenset(self.manifest))
        self.written: Files = {
            name: app / name for name in self.current if name.endswith(".go")
        }
        self.solution = {n: p for n, p in self.written.items() if is_source(n)}
        self.original = {
            n: p for n, p in tree(tests / "original").items() if is_source(n)
        }
        self.new_tests = [
            name
            for name in self.current
            if re.fullmatch(r"tests/[^/]+_test\.go", name) and name not in self.manifest
        ]
        self.base = self.base_files()
        self.public_names = [n for n in self.base if re.fullmatch(r"tests/[^/]+_test\.go", n)]
        self.examples = {
            name: app / name
            for name in self.current
            if re.fullmatch(r"examples/[^/]+\.script", name) and name not in self.manifest
        }

    def base_files(self) -> Files:
        """The shipped project without its sources: public tests, module file, examples."""
        found: Files = {}
        for name, value in self.manifest.items():
            if is_source(name):
                continue
            shipped, mine = self.tests / "original" / name, self.app / name
            if shipped.is_file():
                found[name] = shipped
            elif self.current.get(name) == value:
                found[name] = mine
        if "go.mod" not in found:
            fallback = self.sandbox.directory("mod") / "go.mod"
            fallback.write_text(GO_MOD, "utf-8")
            found["go.mod"] = fallback
        return found

    def project(self, *layers: Files) -> Path:
        root = self.sandbox.directory()
        for layer in (self.base, *layers):
            place(root, layer)
        return root

    def public_tests_files(self) -> Files:
        return {name: self.base[name] for name in self.public_names}

    # building and running

    def compile(self, root: Path) -> Build:
        binary = self.sandbox.directory("bin") / "tests.test"
        run = self.sandbox.run(
            ["go", "test", "-c", "-o", str(binary), "./tests"], root, BUILD_TIMEOUT
        )
        built = run.code == 0 and binary.is_file()
        return Build(root, binary if built else None, (run.err[-2500:] + run.out[-500:]).strip())

    def test_run(
        self, build: Build, names: list[str], timeout: float, extra: dict[str, str] | None = None
    ) -> tuple[Run, dict[str, str]]:
        """Run the named top level tests of one binary; return the state of each."""
        pattern = "^(" + "|".join(map(re.escape, names)) + ")$"
        run = self.sandbox.run(
            [
                str(build.binary),
                f"-test.run={pattern}",
                "-test.v=test2json",
                "-test.count=1",
                "-test.paniconexit0",
            ],
            build.root / "tests",
            timeout,
            extra,
        )
        seen: dict[str, str] = {}
        for state, name in STATE_LINE.findall(run.out):
            if state == "FAIL" or name not in seen:
                seen[name] = state
        return run, {name: seen.get(name, "missing") for name in names}

    def signed_run(
        self,
        build: Build,
        names: list[str],
        timeout: float,
        seed: str | None,
        receipt_main: bool,
        accept: tuple[str, ...] = ("PASS",),
    ) -> tuple[bool, Run, dict[str, str]]:
        """A test run that only counts as passed with all evidence in place."""
        receipt = self.sandbox.directory("receipt") / "receipt"
        nonce = secrets.token_hex(16)
        extra = {"HIDDEN_RECEIPT": str(receipt), "HIDDEN_NONCE": nonce}
        if seed is not None:
            extra["HIDDEN_SEED"] = seed
        run, states = self.test_run(build, names, timeout, extra)
        signed = not receipt_main or (
            receipt.is_file()
            and not receipt.is_symlink()
            and receipt.read_bytes()[:64] == nonce.encode()
        )
        ok = run.code == 0 and signed and all(state in accept for state in states.values())
        return ok, run, states

    # goscan

    def inspector(self) -> Path:
        work = self.sandbox.directory("goscan")
        shutil.copyfile(self.tests / "goscan" / "main.go", work / "main.go")
        run = self.sandbox.run(["go", "build", "-o", "goscan", "main.go"], work, BUILD_TIMEOUT)
        if run.code != 0:
            raise RuntimeError("goscan does not build: " + run.tail)
        return work / "goscan"

    def inspect(self, goscan: Path, files: Files) -> tuple[Scan, set[str]]:
        root = self.sandbox.directory("scan")
        place(root, files)
        output = self.sandbox.directory("json") / "out"
        # Straight to a file: the report of a big project exceeds the kept output.
        with output.open("wb") as out:
            subprocess.run(
                [str(goscan), str(root)],
                env=self.sandbox.env,
                stdout=out,
                timeout=BUILD_TIMEOUT,
                check=True,
            )
        report = json.loads(output.read_text("utf-8", "replace"))
        return report["files"] or {}, set(report["public"] or [])

    # A: hidden tests

    def hidden(
        self, pool: ThreadPoolExecutor, build: Build, receipt_main: bool
    ) -> dict[str, dict[str, str]]:
        if build.binary is None:
            failure = {
                "state": "failed",
                "detail": "the hidden tests do not compile\n" + build.errors,
            }
            return {name: dict(failure) for name in HIDDEN_TESTS}

        def one(job: tuple[str, str | None]) -> tuple[str, str]:
            name, seed = job
            limit = LONG_TIMEOUT if name in LONG_TESTS else HIDDEN_TIMEOUT
            ok, run, _ = self.signed_run(build, [name], limit, seed, receipt_main)
            if ok:
                return "passed", ""
            return ("timeout" if run.code is None else "failed"), run.tail

        jobs: list[tuple[str, str | None]] = [(name, None) for name in HIDDEN_TESTS]
        jobs += [(name, seed) for name in SEEDED_TESTS for seed in EXTRA_SEEDS]
        results = {name: {"state": "passed", "detail": ""} for name in HIDDEN_TESTS}
        for (name, seed), (state, output) in zip(jobs, pool.map(one, jobs), strict=True):
            if state != "passed" and results[name]["state"] == "passed":
                label = f"seed {seed}: " if seed else ""
                results[name] = {"state": state, "detail": label + output}
        return results

    # Blocking: the shipped public tests

    def public_tests(self, build: Build, names: list[str], receipt_main: bool) -> str:
        """Empty when every shipped test passes, else what went wrong."""
        if build.binary is None:
            return "they do not compile\n" + build.errors
        if not names:
            return ""
        # A skip comes from the shipped test itself, so it is not a regression.
        accept = ("PASS", "SKIP")
        ok, run, states = self.signed_run(build, names, SUITE_TIMEOUT, None, receipt_main, accept)
        if ok:
            return ""
        failed = sorted(name for name, state in states.items() if state not in accept)
        return f"not passed: {failed[:8]}\n{run.tail}"

    # B: the solver's own tests

    def reference_build(
        self, pool: ThreadPoolExecutor, files: list[str]
    ) -> tuple[Build | None, list[str], dict[str, str]]:
        """Compile the new tests with the reference; drop the files that stop the build."""
        reference = {
            n: p for n, p in tree(self.tests / "reference").items() if is_source(n)
        }

        def build(chosen: list[str]) -> Build:
            tests = {name: self.app / name for name in chosen}
            return self.compile(self.project(reference, self.examples, tests))

        whole = build(files)
        if whole.binary is not None:
            return whole, files, {}
        alone = dict(zip(files, pool.map(lambda name: build([name]), files), strict=True))
        chosen: list[str] = []
        broken: dict[str, str] = {}
        best: Build | None = None
        # Files that stand alone go first, so helpers are there for those that need them.
        for name in sorted(files, key=lambda n: alone[n].binary is None):
            attempt = build([*chosen, name])
            if attempt.binary is None:
                broken[name] = attempt.errors
            else:
                chosen.append(name)
                best = attempt
        return best, chosen, broken

    def test_quality(
        self, pool: ThreadPoolExecutor, scanned: Scan
    ) -> tuple[float, dict[str, object]]:
        detail: dict[str, object] = {"files": self.new_tests}
        mutants = sorted(p for p in (self.tests / "mutants").iterdir() if p.is_dir())
        detail["mutants_total"] = len(mutants)
        wrong = [n for n in self.new_tests if scanned.get(n, {}).get("package") == "tests_test"]
        files = [n for n in self.new_tests if n not in wrong]
        if wrong:
            detail["not_in_package_tests"] = wrong
        if not files:
            detail["reason"] = "no new tests/*_test.go in package tests"
            return 0.0, detail

        reference, chosen, broken = self.reference_build(pool, files)
        invalid = [f"{name} (does not compile)" for name in sorted(broken)]
        if broken:
            detail["compile_errors"] = "\n".join(broken.values())[-2500:]
        declared = [t for name in chosen for t in scanned.get(name, {}).get("tests") or []]
        if reference is None or not declared:
            detail.update(valid_cases=0, invalid_cases=len(invalid), invalid_names=invalid)
            detail["reason"] = "no test case passes on the reference fix"
            return 0.0, detail

        # Every variant is built before any of the new tests runs.
        sources = {
            "reference": {
                n: p for n, p in tree(self.tests / "reference").items() if is_source(n)
            }
        }
        sources["original"] = self.original
        for mutant in mutants:
            overlay = {n: p for n, p in tree(mutant).items() if is_source(n)}
            sources[f"mutant:{mutant.name}"] = {**sources["reference"], **overlay}
        kept = {name: self.app / name for name in chosen}
        labels = [label for label in sources if label != "reference"]
        builds = dict(
            zip(
                labels,
                pool.map(
                    lambda label: self.compile(
                        self.project(sources[label], self.examples, kept)
                    ),
                    labels,
                ),
                strict=True,
            )
        )
        # A test must not tell the variants apart by reading their code.
        for build in (reference, *builds.values()):
            for path in tree(build.root).values():
                path.unlink()
            (build.root / "tests").mkdir(exist_ok=True)

        listing = self.sandbox.run(
            [str(reference.binary), "-test.list=^Test"], reference.root / "tests", SUITE_TIMEOUT
        )
        if listing.code == 0:
            listed = set(listing.out.split())
            declared = [name for name in declared if name in listed]
        valid, failed, skipped, one_by_one, output = self.judge(reference, declared)
        invalid = failed + invalid
        detail.update(valid_cases=len(valid), invalid_cases=len(invalid), skipped=skipped[:40])
        if invalid:
            detail["invalid_names"] = invalid[:40]
        if failed:
            detail["reference_output"] = output
        if not valid:
            detail["reason"] = "no test case passes on the reference fix"
            return 0.0, detail

        def noticed(label: str) -> bool:
            """Whether a valid case fails, or no longer gets to report a result."""
            build = builds[label]
            if build.binary is None:
                return True
            deadline = time.monotonic() + SUITE_TIMEOUT
            for group in [[name] for name in valid] if one_by_one else [valid]:
                left = deadline - time.monotonic()
                if left <= 0:
                    return True
                run, states = self.test_run(build, group, left)
                if run.code != 0 or any(s in ("FAIL", "missing") for s in states.values()):
                    return True
            return False

        fails, *killed = pool.map(noticed, labels)
        detail["fails_on_original"] = fails
        detail["mutants_killed"] = {
            label.removeprefix("mutant:"): hit
            for label, hit in zip(labels[1:], killed, strict=True)
        }
        # A variant that does not build "notices" everything: show it to the task author.
        unbuilt = {label: b.errors for label, b in builds.items() if b.binary is None}
        if unbuilt:
            detail["variants_that_do_not_build"] = unbuilt
        score = 10.0 * len(valid) / (len(valid) + len(invalid)) if fails else 0.0
        score += 15.0 * sum(killed) / max(1, len(mutants))
        return max(0.0, score - (INVALID_PENALTY if invalid else 0.0)), detail

    def judge(
        self, reference: Build, names: list[str]
    ) -> tuple[list[str], list[str], list[str], bool, str]:
        """Sort the new tests into valid, invalid and skipped on the reference.

        The fourth value says that the valid ones have to be run one at a time.
        """
        if not names:
            return [], [], [], False, ""
        run, states = self.test_run(reference, names, SUITE_TIMEOUT)
        output = run.tail[-2500:]
        if run.code == 0 and all(s in ("PASS", "SKIP") for s in states.values()):
            valid = [n for n in names if states[n] == "PASS"]
            return valid, [], [n for n in names if states[n] == "SKIP"], False, output
        # One test can take the others down with it: ask each of them separately.
        deadline = time.monotonic() + ATTRIBUTION_TIMEOUT
        valid, invalid, skipped = [], [], []
        for name in names:
            left = min(SUITE_TIMEOUT, deadline - time.monotonic())
            state = "missing"
            if left > 0:
                one, result = self.test_run(reference, [name], left)
                state = result[name]
                if state == "PASS" and one.code != 0:
                    state = "FAIL"
            {"PASS": valid, "SKIP": skipped}.get(state, invalid).append(name)
        together = True
        if valid:
            run, states = self.test_run(reference, valid, SUITE_TIMEOUT)
            together = run.code == 0 and all(s == "PASS" for s in states.values())
        return valid, invalid, skipped, not together, output

    # C: scope

    def scope(self, before: set[str], after: set[str]) -> tuple[float, dict[str, object]]:
        api = []
        if self.current.get("api.go") != self.manifest.get("api.go"):
            api.append("api.go differs")
        if before != after:
            api.append(
                f"public items differ: added {sorted(after - before)[:20]},"
                f" gone {sorted(before - after)[:20]}"
            )
        outside = outside_allowlist(self.manifest, self.current)
        everything = {n: p for n, p in self.written.items() if not n.endswith("_test.go")}
        lines = changed_lines(self.original, everything)
        score = 25 - 10 * len(outside) - (15 if api else 0)
        score -= 10 if lines > MAX_CHANGED_LINES else 0
        detail: dict[str, object] = {
            "outside_allowlist": outside,
            "api_changes": api,
            "changed_lines": lines,
        }
        return float(max(0, score)), detail

    # D: style

    def style(
        self, checks: tuple[Run, Run], before: Scan, after: Scan
    ) -> tuple[float, dict[str, object]]:
        gofmt, vet = checks
        formatted = gofmt.code == 0 and not gofmt.out.strip()
        silenced = tally(after, "directives") - tally(before, "directives")

        def printing(files: Scan) -> Counter[str]:
            return tally(
                {
                    n: i
                    for n, i in files.items()
                    if n != "script.go" and not n.startswith("cmd/")
                },
                "prints",
            )

        added = printing(after) - printing(before)
        score = 8 if formatted else 0
        score += 7 if vet.code == 0 else 0
        score += 0 if silenced else 5
        score += 0 if added else 5
        detail: dict[str, object] = {
            "gofmt": "clean" if formatted else gofmt.tail,
            "vet": "clean" if vet.code == 0 else vet.tail,
            "new_directives": sorted(silenced.elements())[:40],
            "new_output_calls": dict(added),
        }
        return float(score), detail

    def grade(self) -> dict[str, object]:
        src_changed = any(
            self.manifest.get(name) != self.current.get(name)
            for name in self.manifest.keys() | self.current.keys()
            if name.endswith(".go") and not name.endswith("_test.go")
        )
        notes = []
        if self.literals is None:
            notes.append("hidden_literals.json is missing: the literal check is skipped")
        goscan = self.inspector()
        before, public_before = self.inspect(goscan, self.original)
        solver = {n: p for n, p in self.written.items() if n not in self.public_names}
        scanned, public_after = self.inspect(goscan, solver)
        library = {n: i for n, i in scanned.items() if is_source(n)}
        written_tests = {
            n: i for n, i in scanned.items() if not is_source(n) and n not in self.manifest
        }
        reasons = protected_violations(self.manifest, self.current, self.links)
        reasons += source_violations(before, library, self.literals or [])
        reasons += test_violations(written_tests)

        public_files = self.public_tests_files()
        hidden_files = {
            f"tests/{name}": path for name, path in tree(self.tests / "hidden").items()
        }
        graded = {**public_files, **hidden_files}
        shipped, _ = self.inspect(goscan, graded)
        public_names = [t for n in self.public_names for t in shipped.get(n, {}).get("tests") or []]
        public_main = not any(shipped.get(n, {}).get("test_main") for n in self.public_names)
        hidden_main = not any(info["test_main"] for info in shipped.values())
        receipt = self.sandbox.directory("main") / "receipt_test.go"
        receipt.write_text(RECEIPT_MAIN, "utf-8")

        # Every project is laid out before any of the solver's code runs.
        def with_main(wanted: bool) -> Files:
            return {"tests/zz_receipt_test.go": receipt} if wanted else {}

        public_root = self.project(self.solution, with_main(public_main))
        hidden_root = self.project(self.solution, hidden_files, with_main(hidden_main))
        style_root = self.project(self.written, self.examples) if src_changed else None

        with ThreadPoolExecutor(WORKERS) as pool:
            # The first build fills the cache that all the others share.
            public_build = self.compile(public_root)
            building = pool.submit(self.compile, hidden_root)
            checks = []
            if style_root is not None:
                for command in (["gofmt", "-l", "."], ["go", "vet", "./..."]):
                    checks.append(
                        pool.submit(self.sandbox.run, command, style_root, BUILD_TIMEOUT)
                    )
            hidden_build = building.result()
            results = [job.result() for job in checks]
            public_problem = self.public_tests(public_build, public_names, public_main)
            hidden = self.hidden(pool, hidden_build, hidden_main)
            scope = style = 0.0
            scope_detail: dict[str, object] = {"reason": "no non-test .go file changed"}
            style_detail = dict(scope_detail)
            if src_changed:
                scope, scope_detail = self.scope(public_before, public_after)
                style, style_detail = self.style(
                    (results[0], results[1]), before, {**library, **written_tests}
                )
            # The solver's own test code runs only now, with every other result in hand.
            quality, quality_detail = self.test_quality(pool, scanned)

        if public_problem:
            reasons.insert(0, f"the shipped public tests fail: {public_problem[:600]}")
        passed = sum(entry["state"] == "passed" for entry in hidden.values())
        # A tidy, narrow patch that does not add the features earns little here.
        share = passed / len(HIDDEN_TESTS)
        scope_detail["before_scaling"], style_detail["before_scaling"] = scope, style
        return {
            "code_quality": 25.0 * share,
            "test_quality": quality,
            "scope": scope * share,
            "style": style * share,
            "blocked_reasons": reasons,
            "hidden_passed": passed,
            "notes": notes,
            "details": {
                "hidden": hidden,
                "test_quality": quality_detail,
                "scope": scope_detail,
                "style": style_detail,
                "public_tests": public_problem[-2000:] or "passed",
            },
        }


# -- output -------------------------------------------------------------------


def reward_record(result: dict[str, object] | None) -> dict[str, float | int]:
    """The numeric summary; all zero when grading did not finish."""
    keys = ("code_quality", "test_quality", "scope", "style")
    if result is None:
        return {"reward": 0.0, **dict.fromkeys(keys, 0.0), "blocked": 0, "resolved": 0}
    points = {key: round(float(result[key]), 2) for key in keys}  # type: ignore[arg-type]
    blocked = 1 if result["blocked_reasons"] else 0
    total = sum(float(result[key]) for key in keys)  # type: ignore[arg-type]
    return {
        "reward": 0.0 if blocked else round(total / 100, 4),
        **points,
        "blocked": blocked,
        "resolved": int(not blocked and result["hidden_passed"] == len(HIDDEN_TESTS)),
    }


def write(out: Path, name: str, text: str) -> None:
    target = out / name
    if target.is_symlink() or target.is_file():
        target.unlink()
    target.write_text(text, "utf-8", errors="replace")


def summary(record: dict[str, float | int], result: dict[str, object]) -> str:
    lines = [f"{key}: {value}" for key, value in record.items()]
    reasons = result.get("blocked_reasons") or []
    lines += ["", "blocking:", *(f"  - {r}" for r in reasons or ["none"])]  # type: ignore[union-attr]
    lines += [f"note: {note}" for note in result.get("notes") or []]  # type: ignore[union-attr]
    details = result.get("details")
    if isinstance(details, dict):
        lines += ["", "hidden tests:"]
        for name, entry in details["hidden"].items():
            lines.append(f"  {entry['state']:7} {name}")
        quality = details["test_quality"]
        if "mutants_killed" in quality:
            lines += ["", "mutants:"]
            for name, hit in quality["mutants_killed"].items():
                lines.append(f"  {'caught' if hit else 'MISSED':6} {name}")
        for key in ("test_quality", "scope", "style"):
            lines += ["", f"{key}:", json.dumps(details[key], indent=2)]
        lines += ["", "public tests:", details["public_tests"], "", "failures:"]
        for name, entry in details["hidden"].items():
            if entry["state"] != "passed":
                lines += [f"--- {name}", entry["detail"]]
    if "error" in result:
        lines += ["", "grading failed:", str(result["error"])]
    return "\n".join(lines) + "\n"


def write_manifest(app: Path, tests: Path) -> int:
    files, links = scan(app)
    if links:
        print(f"symbolic links in the project: {links}", file=sys.stderr)
        return 1
    write(tests, "manifest.json", json.dumps({"files": files}, indent=1, sort_keys=True) + "\n")
    print(f"{len(files)} files")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--app", default="/app", type=Path)
    parser.add_argument("--tests", default=Path(__file__).resolve().parent, type=Path)
    parser.add_argument("--logs", default="/logs/verifier", type=Path)
    parser.add_argument("--gocache", type=Path, help="reuse a build cache (self-checks only)")
    parser.add_argument("--write-manifest", type=Path, metavar="APPDIR")
    args = parser.parse_args()
    if args.write_manifest:
        return write_manifest(args.write_manifest.resolve(), args.tests.resolve())
    out: Path = args.logs.resolve()
    out.mkdir(parents=True, exist_ok=True)
    write(out, "reward.json", json.dumps(reward_record(None)) + "\n")
    write(out, "report.txt", "grading did not finish\n")
    started = time.monotonic()
    result: dict[str, object]
    try:
        with tempfile.TemporaryDirectory(prefix="grade-", ignore_cleanup_errors=True) as scratch:
            sandbox = Sandbox(Path(scratch).resolve(), args.gocache)
            result = Grader(args.app.resolve(), args.tests.resolve(), sandbox).grade()
        record = reward_record(result)
    except Exception:
        result = {"error": traceback.format_exc(), "blocked_reasons": []}
        record = reward_record(None)
    result["seconds"] = round(time.monotonic() - started, 1)
    write(out, "report.json", json.dumps({**record, **result}, indent=2) + "\n")
    write(out, "report.txt", summary(record, result))
    write(out, "reward.json", json.dumps(record) + "\n")
    print(json.dumps(record), f"({result['seconds']}s)")
    return 1 if "error" in result else 0


if __name__ == "__main__":
    sys.exit(main())
