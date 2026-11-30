import json
import os
import subprocess as sp
import sys
from fnmatch import fnmatch
from pathlib import Path

PLATFORMS = (
    "linux/amd64",
    "linux/arm64"
)

EXCLUDE_PATTERNS = {
    "Dockerfile": (
        "ruby",
        "poly",  # internal-only: no public release feed, so QD_* download ARGs are empty
    ),
    "internal.Dockerfile": (
        "ruby",
    ),
}

RUNNERS = {
    "linux/amd64": "ubuntu-24.04",
    "linux/arm64": "ubuntu-24.04-arm",
}

TARGET_BRANCH = os.getenv("GITHUB_BASE_REF") or None  # empty outside of pull requests

def changed_in_this_pr(path):
    if TARGET_BRANCH is None:
        raise RuntimeError("this is not a pull request")
    head = os.getenv("GITHUB_SHA")

    try:
        sp.run(["git", "diff", "--no-patch", "--exit-code", f"origin/{TARGET_BRANCH}..{head}", "--", str(path)], check=True)
    except sp.CalledProcessError as exc:
        if exc.returncode == 1:
            return True  # if 1, true
        raise  # if not 0 or 1, raise an exception

    return False  # if 0, false

result = []
dockerfiles_dir = Path("dockerfiles")

if dockerfiles_dir.exists():
    for product_dir in dockerfiles_dir.glob("*"):
        if product_dir.name == "base":
            continue  # Not a product

        for dockerfile, excluded in EXCLUDE_PATTERNS.items():
            if any(fnmatch(product_dir.name, pattern) for pattern in excluded):
                continue  # Excluded by EXCLUDE_PATTERNS

            if not (product_dir / dockerfile).exists():
                continue  # Dockerfile missing

            if TARGET_BRANCH is not None and not changed_in_this_pr(f"dockerfiles/{product_dir.name}/{dockerfile}"):
                continue  # This is a PR and this Dockerfile was unchanged

            for platform in PLATFORMS:
                result.append({
                    "linter": product_dir.name,
                    "dockerfile": dockerfile,
                    "platform": platform,
                    "runner": RUNNERS[platform],
                })

if TARGET_BRANCH is None and not result:
    sys.exit("no product Dockerfile found")  # an empty matrix outside PRs means the build silently tests nothing

json.dump(result, sys.stdout, ensure_ascii=False)
json.dump(result, sys.stderr, ensure_ascii=False, indent="\t")
