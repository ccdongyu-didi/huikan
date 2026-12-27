"""Run the local server and rebuild it when project sources change."""

import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parent


def source_state():
    files = [*ROOT.glob("*.go"), ROOT / "go.mod", ROOT / "go.sum"]
    files.extend(path for path in (ROOT / "internal").rglob("*")
                 if path.suffix in {".go", ".html", ".css", ".js", ".csv", ".py", ".sql"})
    state = {}
    for path in files:
        try:
            state[path.relative_to(ROOT)] = path.stat().st_mtime_ns
        except FileNotFoundError:
            continue
    return state


def stop(process):
    if process is None or process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait()


def main():
    def shutdown(_signum, _frame):
        raise KeyboardInterrupt

    signal.signal(signal.SIGTERM, shutdown)
    process = None
    go = os.environ.get("GO_BIN", "go")
    with tempfile.TemporaryDirectory(prefix="huikan-dev-") as directory:
        binary = Path(directory) / "huikan"
        previous = None
        try:
            while True:
                current = source_state()
                if current != previous:
                    previous = current
                    print("正在构建复盘工作台…", flush=True)
                    result = subprocess.run([go, "build", "-o", str(binary), "."], cwd=ROOT)
                    if result.returncode == 0:
                        stop(process)
                        process = subprocess.Popen([str(binary)], cwd=ROOT)
                    else:
                        print("构建失败，继续等待文件修改。", flush=True)
                time.sleep(0.5)
        except KeyboardInterrupt:
            pass
        finally:
            stop(process)


if __name__ == "__main__":
    main()
