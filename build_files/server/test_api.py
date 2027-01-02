"""Test the dispatcher on loopback and optionally the pinned New API binary."""
import asyncio
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
from unittest.mock import AsyncMock, call, patch

from aiohttp import ClientSession, web
from aiohttp.test_utils import TestServer
from aiohttp.web import StreamResponse

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "server_files/usr/libexec/my-fedora-ai"))
import backend
import benchmark
import capacity
import gateway
import router


async def run(binary, temp):
    password = secrets.token_hex(24)
    creds = {role: dict(username="test" + role, password=secrets.token_hex(20))
             for role in ("admin", "owner")}
    creds["internal"] = password
    catalog_path = Path(__file__).resolve().parents[2] / "server_files/etc/my-fedora-ai/profiles.json"
    with patch.object(backend, "CATALOG", catalog_path):
        catalog = backend.profiles("cuda")
    profiles = {name: catalog[name] for name in ("qwen4", "asm-test", "qwen4-256k", "qwen4-basalt")}
    profiles["unloaded"] = {}
    long_prompt, _ = benchmark.prompt(260000)
    router.LOCK = temp / "gpu.lock"
    backend.READY = temp
    (temp / "cuda").mkdir(exist_ok=True)
    for name in ("qwen4", "asm-test"):
        (temp / "cuda" / name).write_text("ready")

    async def engine(req):
        body = await req.json()
        assert body["model"] == "synthetic"
        if body["messages"][0]["content"] != "Hi":
            assert body["messages"][0]["content"] == long_prompt
        msg = {"role": "assistant", "content": "OK"}
        if body.get("stream"):
            return web.Response(content_type="text/event-stream",
                text='data: {"choices":[{"index":0,"delta":{"content":"OK"}}]}\n\ndata: [DONE]\n\n')
        return web.json_response({"id": "test", "object": "chat.completion", "model": "synthetic",
                                  "choices": [{"index": 0, "message": msg, "finish_reason": "stop"}]})

    fake = web.Application(client_max_size=8 * 1024**2)
    fake.router.add_post(router.CHAT, engine)
    async with ClientSession() as session, TestServer(fake) as worker:
        route = router.Dispatcher(session, profiles, password, "cuda")
        route.load = AsyncMock(return_value="synthetic")
        route.set_power = AsyncMock()
        router.ENGINE = str(worker.make_url("")).rstrip("/")
        async with TestServer(router.application(route, True)) as private, \
                TestServer(router.application(route)) as public:
            gateway.UPSTREAM = str(private.make_url("")).rstrip("/")
            from aiohttp.test_utils import unused_port
            port = unused_port()
            gateway.BASE = router.BASE = f"http://127.0.0.1:{port}"
            env = dict(HOST=router.HOST, SQLITE_PATH=str(temp / "test.db"),
                       SESSION_SECRET=secrets.token_hex(), CRYPTO_SECRET=secrets.token_hex())
            proc = subprocess.Popen([binary, "--port", str(port)], cwd=temp, env=env,
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            try:
                await asyncio.to_thread(gateway.bootstrap, creds, {"qwen4": {}})
                await asyncio.to_thread(gateway.bootstrap, creds, profiles)
                admin = gateway.Client()
                admin.login(creds["admin"])
                options = {o["key"]: o["value"] for o in admin.call("GET", "option/")}
                assert options["performance_setting.monitor_cpu_threshold"] == "100"
                assert options["performance_setting.monitor_memory_threshold"] == "90"
                owner = gateway.Client()
                owner.login(creds["owner"])
                key = gateway.issue(owner, "laptop", ["qwen4", "unloaded"], 1, 0)
                url = public.make_url
                auth = {"Authorization": "Bearer " + key}
                assert (await session.get(url("/api/user/self"), headers=auth)).status == 404
                assert (await session.post(url("/check"), headers=auth)).status == 404
                invalid = {"Authorization": "Bearer sk-" + "x" * 44}
                assert (await session.get(url(router.CATALOG), headers=invalid)).status == 401
                assert (await session.get(url(router.CATALOG))).status == 401
                catalog = await (await session.get(url(router.CATALOG), headers=auth)).json()
                assert [m["id"] for m in catalog["data"]] == ["qwen4"], catalog
                chat = {"model": "asm-test", "messages": [{"role": "user", "content": "Hi"}]}
                assert (await session.post(url(router.CHAT), headers=auth, json=chat)).status >= 400
                route.load.assert_not_called()
                chat["model"] = "qwen4"
                for stream in (False, True):
                    chat["stream"] = stream
                    response = await session.post(url(router.CHAT), headers=auth, json=chat)
                    result = await response.text()
                    assert response.status == 200 and "OK" in result, (response.status, result)
                    assert ("[DONE]" in result) == stream
                # Exercise the actual gateway's body parser, limits, and key grants.
                for alias in ("qwen4-256k", "qwen4-basalt"):
                    (temp / "cuda" / alias).write_text("ready")
                    chat.update(model=alias, messages=[{"role": "user", "content": long_prompt}])
                    assert (await session.post(url(router.CHAT), headers=auth, json=chat)).status == 403
                    token = gateway.issue(owner, "long", [alias], 1, 0)
                    reply = await session.post(url(router.CHAT), json=chat,
                                               headers={"Authorization": "Bearer " + token})
                    result = await reply.text()
                    assert reply.status == 200 and "[DONE]" in result, (reply.status, result)
                for row in list(gateway.tokens(owner)):
                    owner.call("DELETE", "token/" + str(row["id"]))
                assert (await session.get(url(router.CATALOG), headers=auth)).status >= 400
                assert route.pending == 0
            finally:
                proc.terminate()
                proc.wait(timeout=15)


async def lifecycle(temp):
    async def catalog(request):
        return web.json_response({"data": [{"id": "test-model"}]})

    async def stream(request):
        out = StreamResponse(headers={"Content-Type": "text/event-stream; charset=utf-8"})
        await out.prepare(request)
        await out.write(b'data: {"choices":[]}\n\ndata: [DO')
        await out.write(b'NE]\r\n\r\n')
        return out

    fake = web.Application()
    fake.router.add_get(router.CATALOG, catalog)
    fake.router.add_post(router.CHAT, stream)
    router.LOCK = temp / "gpu.lock"
    backend.READY = temp
    (temp / "cuda").mkdir()
    (temp / "cuda" / "first").write_text("ready")
    gpu = AsyncMock(returncode=0)
    gpu.communicate.return_value = (b"", None)
    async with ClientSession() as session, TestServer(fake) as worker:
        router.ENGINE = str(worker.make_url("")).rstrip("/")
        profiles = {"first": {}, "second": {}}
        route = router.Dispatcher(session, profiles, "internal", "cuda")
        with patch.object(router, "systemctl", new_callable=AsyncMock) as ctl, \
                patch.object(asyncio, "create_subprocess_exec", return_value=gpu):
            for name in ("first", "first", "second"):
                assert await route.load(name) == "test-model"
            assert ctl.await_args_list == [
                call("start", "ai-model@first.service"),
                call("is-active", "--quiet", "ai-model@first.service"),
                call("stop", "ai-model@first.service"),
                call("start", "ai-model@second.service")]
            assert gpu.communicate.await_count == 2
            # Use whole seconds so subtraction at the 30 and 600 s boundaries is exact.
            with patch.object(router, "time") as initial:
                initial.monotonic.return_value = 1000
                cpu = router.Dispatcher(session, profiles, "internal", "cpu")
            assert await cpu.load("first") == "test-model"
            assert gpu.communicate.await_count == 2  # CPU must skip nvidia-smi
            ctl.reset_mock()
            await cpu.set_power(True)
            t = cpu.last_request
            assert router.UNLOAD_AFTER == 600
            await cpu.idle(t + 29, False)
            assert cpu.performance
            await cpu.idle(t + 30, False)
            assert not cpu.performance and cpu.active == "first"
            # Other CPU work can raise the power profile but cannot keep a model resident.
            await cpu.idle(t + 599, True)
            assert cpu.performance and cpu.active == "first"
            cpu.pending = 1
            await cpu.idle(t + 601, False)
            assert cpu.active == "first"
            cpu.pending = 0
            async with cpu.queue:
                await cpu.idle(t + 601, False)
            assert cpu.active == "first"
            await cpu.idle(t + 601, True)
            assert cpu.active is None and cpu.performance
            assert ctl.await_args_list == [
                call("start", "ai-power@throughput-performance.service"),
                call("start", "ai-power@powersave.service"),
                call("start", "ai-power@throughput-performance.service"),
                call("stop", "ai-model@first.service")]
            assert cpu.ready() == {"first"}
            await cpu.idle(t + 631, False)
            assert not cpu.performance
            ctl.reset_mock()
            # Simulate the gateway closing the socket upon receipt of [DONE].
            from aiohttp.test_utils import make_mocked_request
            completed = make_mocked_request("POST", router.CHAT,
                headers={"Authorization": "Bearer internal"})
            completed.json = AsyncMock(return_value={"model": "first", "messages": [], "stream": True})

            async def close_on_done(chunk):
                if b"[DONE]" in chunk:
                    # A stream lasting longer than the entire idle period is still work.
                    clock.monotonic.return_value = t + 1400
                    await cpu.idle(clock.monotonic(), False)
                    assert cpu.active == "first" and cpu.performance
                    raise asyncio.CancelledError

            with patch.object(router.web, "StreamResponse") as response, \
                    patch.object(router, "time") as clock:
                clock.monotonic.return_value = t + 700
                response.return_value.prepare = AsyncMock()
                response.return_value.write = close_on_done
                try:
                    await cpu.dispatch(completed)
                except asyncio.CancelledError:
                    pass
                else:
                    raise AssertionError("Expected early SSE close")
            assert cpu.active == "first" and cpu.pending == 0
            assert completed["generation_finished"]
            assert cpu.last_request == cpu.last_load == t + 1400
            assert ctl.await_args_list == [
                call("start", "ai-power@throughput-performance.service"),
                call("start", "ai-model@first.service")]
            await cpu.idle(t + 1999, False)
            assert cpu.active == "first" and not cpu.performance
            listing = make_mocked_request("GET", router.CATALOG,
                headers={"Authorization": "Bearer internal"})
            assert (await cpu.dispatch(listing)).status == 200
            assert cpu.last_request == cpu.last_load == t + 1400
            await cpu.idle(t + 2000, False)
            assert cpu.active is None and not cpu.performance
            ctl.assert_awaited_with("stop", "ai-model@first.service")
            # A cancelled generation must release both locks and stop its service.
            request = make_mocked_request("POST", router.CHAT,
                headers={"Authorization": "Bearer internal"})
            request.json = AsyncMock(side_effect=lambda: {"model": "first", "messages": []})
            route.relay = AsyncMock(side_effect=asyncio.CancelledError)
            try:
                await route.dispatch(request)
            except asyncio.CancelledError:
                pass
            else:
                raise AssertionError("Cancellation lost")
            assert route.active is None and not route.queue.locked() and route.pending == 0
            ctl.assert_awaited_with("stop", "ai-model@first.service")
            entered, release = asyncio.Event(), asyncio.Event()

            async def stopping(*args):
                if args[0] == "stop":
                    entered.set()
                    await release.wait()

            ctl.side_effect = stopping
            bench = make_mocked_request("POST", "/benchmark",
                headers={"Authorization": "Bearer internal"})
            bench.json = request.json
            route.relay = AsyncMock(return_value=web.Response())
            task = asyncio.create_task(route.dispatch(bench))
            await asyncio.wait_for(entered.wait(), 2)
            task.cancel()
            await asyncio.sleep(0)
            assert route.queue.locked() and route.pending == 1
            release.set()
            assert isinstance((await asyncio.gather(task, return_exceptions=True))[0],
                              asyncio.CancelledError)
            assert not route.queue.locked() and route.active is None
            ctl.side_effect = None
            route.pending = 5
            assert (await route.dispatch(request)).status == 429
            route.pending = 0
            with router.LOCK.open("a") as lock:
                router.fcntl.flock(lock, router.fcntl.LOCK_EX | router.fcntl.LOCK_NB)
                assert (await route.dispatch(request)).status == 503
                assert route.pending == 0


async def windows():
    info = {"loaded": False, "max_context": 262144}
    async def health(req):
        return web.json_response(info)

    fake = web.Application()
    fake.router.add_get("/health", health)
    with patch.object(backend, "CATALOG", Path(__file__).resolve().parents[2] /
                      "server_files/etc/my-fedora-ai/profiles.json"):
        profiles = backend.profiles("cuda")
    async with ClientSession() as session, TestServer(fake) as worker:
        router.ENGINE = str(worker.make_url("")).rstrip("/")
        dispatcher = router.Dispatcher(session, profiles, "internal", "cuda")
        rust, basalt = "qwen4-256k", "qwen4-basalt"
        assert not await dispatcher.verify_window(basalt, {})
        info["loaded"] = True
        assert await dispatcher.verify_window(basalt, {})
        assert await dispatcher.verify_window(rust, {"meta": {"n_ctx": 262144}})
        info["max_context"] = 32768
        for name in (rust, basalt):
            try:
                await dispatcher.verify_window(name, {"meta": {"n_ctx": 8192}})
            except RuntimeError:
                pass
            else:
                raise AssertionError("Unexpected window must not be accepted")


async def recovery(temp):
    from aiohttp.test_utils import make_mocked_request
    profiles = {"first": {}}
    router.LOCK = temp / "gpu.lock"
    with patch.object(backend, "FALLBACK", temp / "fallback"), \
            patch.object(backend, "profiles", return_value=profiles):
        for started in (False, True):
            req = make_mocked_request("POST", router.CHAT,
                headers={"Authorization": "Bearer internal"})
            req.json = AsyncMock(return_value={"model": "first", "messages": []})
            req["response_started"] = started
            route = router.Dispatcher(None, profiles, "internal", "cuda")
            route.set_power = AsyncMock()
            route.infer = AsyncMock(side_effect=[RuntimeError("CUDA lost"), web.Response(status=200)])
            if started:
                try:
                    await route.dispatch(req)
                except RuntimeError:
                    pass
                else:
                    raise AssertionError("an interrupted generation must not be replayed")
                assert route.infer.await_count == 1
            else:
                assert (await route.dispatch(req)).status == 200
                assert route.infer.await_count == 2
            assert route.device == "cpu" and backend.mode() == "cpu"
            assert not route.pending and not route.queue.locked()
            backend.FALLBACK.unlink()
        route = router.Dispatcher(None, {"unprepared": {}}, "internal", "cuda")
        assert not await route.fallback("unprepared")
        assert not backend.FALLBACK.exists()
        for reason in (capacity.InsufficientMemory("low RAM"), RuntimeError("CUDA lost")):
            route = router.Dispatcher(None, {"first": {"cuda_only": True}}, "internal", "cuda")
            route.set_power = AsyncMock()
            route.infer = AsyncMock(side_effect=reason)
            route.fallback = AsyncMock()
            try:
                await route.dispatch(req)
            except RuntimeError as err:
                assert err == reason
            else:
                raise AssertionError("A CUDA-only model cannot run on CPU")
            route.fallback.assert_not_called()


if __name__ == "__main__":
    if len(sys.argv) > 2:
        raise SystemExit("Usage: test_api.py [path/to/new-api]")
    with tempfile.TemporaryDirectory() as tmp:
        asyncio.run(lifecycle(Path(tmp)))
        asyncio.run(windows())
        asyncio.run(recovery(Path(tmp)))
        print("Dispatcher lifecycle: OK")
        if len(sys.argv) == 2:
            asyncio.run(run(Path(sys.argv[1]).resolve(), Path(tmp)))
            print("New API + dispatcher: OK")
