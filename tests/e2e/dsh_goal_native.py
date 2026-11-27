"""在Linux隔离目录验证真实DSH目标与并行子任务；无手机渠道，不改日常profile。"""
import argparse
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import time
import urllib.request

import yaml

ROOT = Path(__file__).resolve().parents[2]


def verify(run, exercise_lifecycle):
    """按真实轮次分段核对，下一轮自动已读不属于状态观察的副作用。"""
    events = json.loads((run / "hub-events.json").read_text())
    samples = json.loads((run / "snapshots.json").read_text())
    final = json.loads((run / "snapshot.final.json").read_text())
    lifecycle = [json.loads(line) for line in (run / "lifecycle.jsonl").read_text().splitlines()]
    intermediate = next((e for e in lifecycle if e["type"] == "turn/end"
                         and e.get("progressingChildren", 0) > 0
                         and (e.get("goal") or {}).get("phase") == "active"), None)
    assert intermediate is not None, "未复现有子任务运行时的主轮次结束"
    stage = next(e for e in events if e["kind"] == "turn.completed" and e.get("sequence") == intermediate["seq"])
    assert stage.get("session_state") == "running"
    observed = [s for s in samples if any(v["last_event_id"] == stage["event_id"] for v in s["sessions"])]
    assert observed and all(next(v for v in s["sessions"] if v["last_event_id"] == stage["event_id"])["state"] == "running" for s in observed)
    assert any(any(e["event_id"] == stage["event_id"] and e["valid"] and not e["read"] for e in s["unread"]) for s in observed)
    assert any(e["type"] == "goal/changed" and e.get("operation") == "complete" for e in lifecycle)
    assert len(final["sessions"]) == 1 and final["sessions"][0]["state"] == "idle"
    assert all(e["session_id"] == stage["session_id"] for e in events), "子代理事件不应进入Hub"
    result = {"sessions": 1, "events": len(events), "stage_unread_and_running": True,
              "running_children": intermediate["progressingChildren"],
              "observed_running_seconds": observed[-1]["at"] - observed[0]["at"],
              "goal_completed": True, "production_events_sent": False,
              "receipt": json.loads((run / "receipt.json").read_text())}
    if exercise_lifecycle:
        transitions = [e["operation"] for e in lifecycle if e["type"] == "test/goal-transition"]
        assert transitions == ["pause", "resume", "block", "resume", "disarm", "resume"]
        assert not any(e["type"] == "test/failure" for e in lifecycle)
        next_turn = min(e["position"] for e in events if e["position"] > stage["position"] and e["kind"] in ["activity.observed", "session.resumed"])
        observations = [e for e in events if e["kind"] == "session.observed" and stage["position"] < e["position"] < next_turn]
        assert len(observations) == 6
        for event in observations:
            recorded = [s for s in samples if any(v["last_event_id"] == event["event_id"] for v in s["sessions"])]
            assert recorded and any(any(e["event_id"] == stage["event_id"] and e["valid"] and not e["read"] for e in s["unread"]) for s in recorded)
        # Goal最终完成仅更新状态，最后一份结果仍然未读且有效。
        latest = max((e for e in events if e["kind"] == "turn.completed"), key=lambda e: e["position"])
        assert any(e["event_id"] == latest["event_id"] and e["valid"] and not e["read"] for e in final["unread"])
        result["native_lifecycle_transitions"] = transitions
    if (run / "execution.json").exists():
        result.update(json.loads((run / "execution.json").read_text()))
        assert result["exit_code"] == 0
    (run / "result.json").write_text(json.dumps(result, indent=2))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--dsh", type=Path)
    parser.add_argument("--provider-overlay", type=Path)
    parser.add_argument("--profile-package", type=Path)
    parser.add_argument("--credentials", type=Path)
    parser.add_argument("--volta", default="volta")
    parser.add_argument("--node", default="24.14.1")
    parser.add_argument("--run-model", action="store_true")
    parser.add_argument("--exercise-lifecycle", action="store_true")
    parser.add_argument("--verify-only", action="store_true")
    args = parser.parse_args()
    run = args.directory.resolve()
    if args.verify_only:
        print(json.dumps(verify(run, args.exercise_lifecycle)))
        return
    if not args.run_model or not all([args.dsh, args.provider_overlay, args.profile_package]):
        parser.error("真实模型须显式提供--run-model、--dsh、--provider-overlay和--profile-package")
    run.mkdir(mode=0o700, parents=True, exist_ok=False)
    home = run / "dsh-home"
    (home / "profiles/headless").mkdir(parents=True)
    shutil.copy2(args.profile_package, home / "profiles/headless/package.json")
    if args.credentials is not None:
        shutil.copy2(args.credentials, home / ".credentials.yaml")
        (home / ".credentials.yaml").chmod(0o600)
    workspace = run / "workspace"
    workspace.mkdir()
    (workspace / "README.md").write_text("这是公开文本的隔离测试目录；不访问其他文件。\n")
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    base = f"http://127.0.0.1:{port}"
    address = "unix:" + str(run / "bridge.sock")
    assert len(address.encode()) < 107, "测试目录路径过长"
    hubcfg = run / "hub.json"
    bridgecfg = run / "bridge.json"
    hubcfg.write_text(json.dumps({"listen": f"127.0.0.1:{port}", "database": str(run / "hub.db"), "push": []}))
    bridgecfg.write_text(json.dumps({"listen": address, "source_id": "dsh-goal-native", "hub_url": base}))
    prior = yaml.safe_load(args.provider_overlay.read_text())
    overlay = [p for p in prior if p.get("id") in ["llm-pi-ai", "agent-default-model"]]
    for row in overlay:
        if row.get("id") == "agent-default-model":
            row["config"]["reasoningEffort"] = "low"
        if row.get("id") == "llm-pi-ai":
            for provider in row["config"]["providers"].values():
                for model in provider.get("models", []):
                    model["maxTokens"] = 4096
    extra = [{"id": "credentials", "disabled": False}, {"id": "session-title-llm", "disabled": True},
             {"id": "goal", "config": {"defaultMaxGoalRounds": 3}}, {"insert": [
                 {"id": "agent-pulse-goal-test", "name": (ROOT / "adapters/dsh/index.js").as_uri(),
                  "config": {"source_id": "dsh-goal-native", "bridge_address": address, "runtime_receipt": str(run / "receipt.json")}},
                 {"id": "goal-probe", "name": (ROOT / "tests/e2e/dsh_goal_probe.mjs").as_uri(),
                  "config": {"output": str(run / "lifecycle.jsonl"), "exerciseLifecycle": args.exercise_lifecycle}}]}]
    patch = run / "overlay.yml"
    patch.write_text(yaml.safe_dump(overlay + extra, allow_unicode=True, sort_keys=False))
    patch.chmod(0o600)
    env = os.environ.copy()
    env.update({"DSH_HOME": str(home), "DSH_TELEMETRY_DISABLED": "1"})
    command = [args.volta, "run", "--node", args.node, str(args.dsh.resolve()), "--profile", "headless",
               "--patch", str(patch), "--json", "--approval-policy", "never", "-"]
    task = """这是一次已授权的隔离验证，工作目录只含公开测试README，不要检查项目或其他文件。请使用Goal模式创建目标（最多3轮）。通过subagent工具启动名为fast的子代理，只回复FAST_OK；再启动名为slow的子代理，让它只运行sleep 35，然后回复SLOW_OK。不得再派生子代理，不得读写其他文件。不要调用wait_agents或任何阻塞工具等待slow；收到fast结果、slow尚未完成时，主代理应先用一条简短最终回复输出“STAGE_OK：fast已核对，slow继续执行”，结束当前轮次但不要完成Goal。等slow结果到达，主代理调用update_goal标记complete，然后最终回复“GOAL_OK：两个结果已核对”。如果某工具不可用或请求失败，立即停止并简短说明，不要无限重试。"""
    if args.exercise_lifecycle:
        task = task.replace("等slow结果到达，主代理调用update_goal标记complete，然后最终回复“GOAL_OK：两个结果已核对”。",
                            "等slow结果到达，主代理只回复“GOAL_OK：两个结果已核对”，不要调用update_goal；测试辅助插件会通过宿主公开接口完成Goal。阶段期间辅助插件会短暂暂停、恢复与阻塞Goal，这是预期测试，不要干预。")
    def get(route):
        with urllib.request.urlopen(base + route, timeout=3) as response:
            return json.load(response)
    processes = []
    with (run / "hub.log").open("wb") as hublog, (run / "bridge.log").open("wb") as blog, \
         (run / "stdout.jsonl").open("wb") as output, (run / "stderr.log").open("wb") as errors:
        try:
            processes.append(subprocess.Popen([str(ROOT / "bin/agent-pulse-hub"), "--config", str(hubcfg)], stdout=hublog, stderr=hublog))
            for _ in range(60):
                try:
                    if get("/healthz")["status"] == "ok":
                        break
                except OSError:
                    time.sleep(.1)
            else:
                raise RuntimeError("隔离Hub未就绪")
            processes.append(subprocess.Popen([str(ROOT / "bin/agent-pulse-bridge"), "serve", "--config", str(bridgecfg)], stdout=blog, stderr=blog))
            for _ in range(60):
                if get("/api/v1/snapshot").get("devices"):
                    break
                time.sleep(.1)
            else:
                raise RuntimeError("隔离Bridge未连接，未启动模型任务")
            process = subprocess.Popen(command, cwd=workspace, env=env, stdin=subprocess.PIPE, stdout=output, stderr=errors, start_new_session=True)
            processes.append(process)
            process.stdin.write(task.encode())
            process.stdin.close()
            samples = []
            deadline = time.monotonic() + 200
            while process.poll() is None and time.monotonic() < deadline:
                snapshot = get("/api/v1/snapshot")
                samples.append({"at": time.time(), "sessions": snapshot["sessions"], "unread": [
                    {k: e.get(k) for k in ["event_id", "kind", "session_state", "valid", "read"]} for e in snapshot["unread"]]})
                time.sleep(.2)
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGTERM)
                process.wait(timeout=10)
                raise RuntimeError("模型任务超过200秒，已停止")
            (run / "execution.json").write_text(json.dumps({"exit_code": process.returncode}))
            (run / "hub-events.json").write_text(json.dumps(get("/api/v1/events?limit=200"), ensure_ascii=False))
            (run / "snapshots.json").write_text(json.dumps(samples))
            (run / "snapshot.final.json").write_text(json.dumps(get("/api/v1/snapshot")))
            print(json.dumps(verify(run, args.exercise_lifecycle)))
        finally:
            for process in reversed(processes):
                if process.poll() is None:
                    process.terminate()
                    try:
                        process.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()


if __name__ == "__main__":
    main()
