import json
import math
import os
import selectors
import statistics
import subprocess
import time
import uuid


def image_id():
    return subprocess.check_output(
        ["docker", "image", "inspect", "-f", "{{.Id}}", "huikan-research:v1"],
        timeout=10,
        text=True,
    ).strip()


def execute(folder, image, code, timeout=25):
    name = "trial-" + uuid.uuid4().hex
    cmd = [
        "docker",
        "run",
        "--pull=never",
        "--rm",
        "-i",
        "--name",
        name,
        "--user=65534:65534",
        "--network=none",
        "--read-only",
        "--cap-drop=ALL",
        "--security-opt=no-new-privileges",
        "--pids-limit=48",
        "--memory=512m",
        "--memory-swap=512m",
        "--cpus=1",
        "--tmpfs=/tmp:size=32m,noexec,nosuid",
        "--log-driver=none",
        "--mount",
        f"type=bind,src={folder.resolve()},dst=/data,readonly",
        image,
    ]
    if "," in str(folder.resolve()) or folder.is_symlink():
        raise ValueError("快照路径无效")
    deadline = time.monotonic() + timeout
    with (
        subprocess.Popen(
            cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT
        ) as proc,
        selectors.DefaultSelector() as sel,
    ):
        try:
            proc.stdin.write(("import random; random.seed(17)\n" + code).encode())
            proc.stdin.close()
            sel.register(proc.stdout, selectors.EVENT_READ)
            output = bytearray()
            while True:
                left = deadline - time.monotonic()
                if left <= 0 or not sel.select(left):
                    raise TimeoutError("实验超时")
                block = os.read(proc.stdout.fileno(), 65536)
                if not block:
                    break
                output.extend(block)
                if len(output) > 1048576:
                    raise ValueError("输出过大")
            if proc.wait(timeout=max(0.1, deadline - time.monotonic())):
                raise ValueError(output.decode(errors="replace")[-1500:])
            return json.loads(output)
        finally:
            if proc.poll() is None:
                proc.kill()
                subprocess.run(
                    ["docker", "rm", "-f", name], capture_output=True, timeout=10
                )


def summarize(groups, refs):
    # 模型只能看到按位置排列的计数和均值。样本引用留在本机。
    if not isinstance(groups, list) or not 1 <= len(groups) <= 24:
        raise ValueError("分组格式")
    stats = []
    for group in groups:
        if group is None:
            stats.append(None)
            continue
        if not isinstance(group, dict) or not group.keys() <= refs:
            raise ValueError("无效样本")
        values = list(group.values())
        if not all(
            type(x) in (int, float) and abs(x) <= 1e10 and math.isfinite(x)
            for x in values
        ):
            raise ValueError("无效数值")
        stats.append(
            [len(group), round(statistics.fmean(values), 5)]
            if len(group) >= 5
            else None
        )
    if not any(stats):
        raise ValueError("没有可用分组")
    return stats
