"""Read a local OpenSpec change and optionally validate or export its review model."""
import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

ROOT = Path.cwd()
DEV = ROOT / "data/devtools"
VIEWS = {"current": "element", "target": "element", "focus": "dynamic"}


def executable(name, fallback):
    path = shutil.which(name) or shutil.which(str(fallback))
    if not path:
        raise SystemExit(f"找不到 {name}，请检查 PATH 或 {fallback}")
    return path


def read_json(*command):
    result = subprocess.run(command, stdout=subprocess.PIPE, text=True)
    if result.returncode:
        raise SystemExit(result.stdout or f"{command[0]} 执行失败")
    return json.loads(result.stdout)


def inspect_change(change):
    cli = executable("openspec", DEV / "openspec/openspec")
    listing = read_json(cli, "list", "--json")
    root = listing.get("root") or {}
    if not root.get("path") or Path(root["path"]).resolve() != ROOT:
        raise SystemExit("请在本地 OpenSpec 项目根目录运行，独立 store 请使用对应的 OpenSpec 命令")
    item = next((c for c in listing["changes"] if c["name"] == change), None)
    if not item:
        raise SystemExit(f"未找到活动变更 {change}。请核对 openspec list --json")
    status = read_json(cli, "status", "--change", change, "--json")
    print(f"{change} · 已勾选 {item['completedTasks']}/{item['totalTasks']} 项开发任务")
    for kind, info in status["artifactPaths"].items():
        files = [os.path.relpath(p) for p in info["existingOutputPaths"]]
        print(f"{kind} · {', '.join(files) or '尚缺'}")
    return cli


def diagrams(change, folder, render):
    review = ROOT / "docs/reviews" / folder
    model = review / "model"
    if review.resolve() != review or model.resolve() != model or not model.is_dir():
        raise SystemExit(f"请确认评审模型目录 {model}，已有目录别名可用 --folder 指定")
    if folder != change:
        readme = review / "README.md"
        if not readme.is_file() or f"openspec/changes/{change}/" not in readme.read_text():
            raise SystemExit(f"无法从 {readme} 核实对应的变更 {change}，请检查目录和提案链接")
    local = DEV / "likec4"
    cli = executable("likec4", local / "node_modules/.bin/likec4")
    if not shutil.which("node"):
        runtime = Path.home() / ".cache/codex-runtimes/codex-primary-runtime/dependencies/node/bin"
        if (runtime / "node").is_file():
            os.environ["PATH"] += os.pathsep + str(runtime)
    if (local / "browsers").is_dir() and Path(cli).is_relative_to(local):
        os.environ.setdefault("PLAYWRIGHT_BROWSERS_PATH", str(local / "browsers"))

    subprocess.run([cli, "validate", model, "--max-warnings", "0"], check=True)
    with tempfile.TemporaryDirectory(dir=review if render else None) as tmp:
        out = Path(tmp)
        data = out / "model.json"
        subprocess.run([cli, "export", "json", model, "--skip-layout", "-o", data], check=True)
        views = json.loads(data.read_text())["views"]
        for name, kind in VIEWS.items():
            view = views.get(name, {})
            if view.get("_type") != kind or not view.get("nodes"):
                raise SystemExit(f"请提供非空的 {kind} 视图 {name}")
        if not render:
            return
        dest = review / "views"
        if dest.is_symlink():
            raise SystemExit("views 目录不能为符号链接")
        filters = [arg for name in VIEWS for arg in ("-f", name)]
        subprocess.run([cli, "export", "png", model, "-o", out, "--flat", "--light",
                        "--sequence", "--no-app-config", *filters], check=True)
        images = [out / f"{name}.png" for name in VIEWS]
        for image in images:
            with image.open("rb") as f:
                if f.read(8) != b"\x89PNG\r\n\x1a\n":
                    raise SystemExit(f"PNG 无效，保留原图 {image.name}")
        dest.mkdir(exist_ok=True)
        for image in images:
            image.replace(dest / image.name)
        print(f"已导出到 {dest}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("change", help="OpenSpec 活动变更 ID")
    parser.add_argument("--folder", help="docs/reviews 下已有目录名，默认与变更 ID 相同")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--check", action="store_true", help="严格校验变更与三张视图")
    mode.add_argument("--render", action="store_true", help="校验后更新 current、target 和 focus PNG")
    args = parser.parse_args()
    folder = args.folder or args.change
    for name in (args.change, folder):
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", name):
            parser.error(f"请提供单个变更或目录名 {name!r}")
    cli = inspect_change(args.change)
    if args.check or args.render:
        subprocess.run([cli, "validate", args.change, "--type", "change", "--strict"], check=True)
        diagrams(args.change, folder, args.render)
        print("变更和视图校验通过，仍需核对设计与源码。")


if __name__ == "__main__":
    try:
        main()
    except (OSError, subprocess.CalledProcessError, ValueError, KeyError) as exc:
        raise SystemExit(f"评审工具执行失败 · {exc}")
