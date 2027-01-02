"""Public allowlist -> New API -> authenticated, serialized inference dispatcher."""
import asyncio
import fcntl
import hmac
import json
import logging
import os
import ssl
import subprocess
import time
from pathlib import Path

from aiohttp import ClientError, ClientSession, ClientTimeout, web
import backend
import lan
import capacity
from certificates import CHAIN
from gateway import BASE

HOST = "127.0.0.1"
CHAT = "/v1/chat/completions"
CATALOG = "/v1/models"
ENGINE = "http://127.0.0.1:18100"
LOCK = Path("/var/lib/ai-router/gpu.lock")
LOG = logging.getLogger("ai-router")
UNLOAD_AFTER = 600
SAVE_AFTER = 30
POLL_SECONDS = 2
LONG_TIMEOUT = 3600
TICKS_PER_SECOND = os.sysconf("SC_CLK_TCK")


def busy_ticks():
    # Aggregate CPU time excluding idle, I/O wait, steal and double-counted guest time.
    with open("/proc/stat") as stats:
        fields = stats.readline().split()
    return sum(int(fields[i]) for i in (1, 2, 3, 6, 7))


async def systemctl(*args):
    child = await asyncio.create_subprocess_exec("systemctl", "--no-ask-password", *args)
    if await child.wait():
        raise RuntimeError("systemctl failed")


class Dispatcher:
    def __init__(self, http, profiles, secret, device):
        self.device = device
        self.http, self.profiles, self.secret = http, profiles, secret
        self.active = None
        self.pending = 0
        self.queue = asyncio.Lock()
        self.last_request = self.last_load = time.monotonic()
        self.performance = False  # systemd applies powersave before starting us
        self.addresses = []
        self.refresh_at = 0
        self.refresh_lock = asyncio.Lock()
        self.tls = None
        self.cert_stamp = None

    def refresh_tls(self):
        stamp = CHAIN.stat().st_mtime_ns
        if stamp != self.cert_stamp:
            self.tls.load_cert_chain(CHAIN)
            self.cert_stamp = stamp

    async def allowed(self, request):
        # Use the socket endpoints, never Host, Forwarded or X-Forwarded-For.
        transport = request.transport
        if not transport:
            return False
        peer = transport.get_extra_info("peername")
        local = transport.get_extra_info("sockname")
        if not peer or not local:
            return False
        if peer[0] == local[0] == HOST:
            return True
        # Refresh after DHCP changes, without invoking ip when the server is idle.
        async with self.refresh_lock:
            if time.monotonic() >= self.refresh_at:
                try:
                    self.addresses = await asyncio.to_thread(lan.interfaces)
                except (OSError, ValueError, KeyError, subprocess.SubprocessError):
                    self.addresses = []
                    LOG.warning("Unable to determine local networks, refusing LAN requests")
                self.refresh_at = time.monotonic() + 2
        return lan.on_link(peer[0], local[0], self.addresses)

    async def set_power(self, performance):
        if self.performance == performance:
            return
        profile = "throughput-performance" if performance else "powersave"
        self.performance = None
        try:
            await systemctl("start", f"ai-power@{profile}.service")
        except (RuntimeError, OSError):
            LOG.warning("Could not switch TuneD to %s", profile)
        else:
            self.performance = performance

    async def idle(self, now, busy):
        # Never cancel a generation, including long streams or a cold start.
        if self.pending or self.queue.locked():
            return
        async with self.queue:
            if self.active and now - self.last_request >= UNLOAD_AFTER:
                name = self.active
                await self.stop()
                LOG.info("Unloaded %s after %d idle seconds", name, UNLOAD_AFTER)
            if busy:
                self.last_load = now
                await self.set_power(True)
            elif now - self.last_load >= SAVE_AFTER:
                await self.set_power(False)

    async def monitor(self):
        previous, ticks = time.monotonic(), busy_ticks()
        high = False
        while True:
            await asyncio.sleep(POLL_SECONDS)
            now, current = time.monotonic(), busy_ticks()
            # Two consecutive intervals using at least 80% of one core.
            busy = current - ticks >= 0.8 * (now - previous) * TICKS_PER_SECOND
            previous, ticks = now, current
            try:
                try:
                    self.refresh_tls()
                except OSError:
                    LOG.warning("TLS refresh failed, keeping the previous certificate")
                await self.idle(now, busy and high)
            except (OSError, RuntimeError):
                LOG.exception("Idle maintenance failed, will retry")
            high = busy

    def ready(self):
        return backend.ready_names(self.profiles, self.device)

    async def stop(self):
        if self.active:
            # A benchmark client can close immediately after the final SSE chunk.
            # Keep the queue locked until systemd has really stopped the worker.
            job = asyncio.create_task(systemctl("stop", f"ai-model@{self.active}.service"))
            try:
                await asyncio.shield(job)
            except asyncio.CancelledError:
                await job
                self.active = None
                raise
            self.active = None

    async def verify_window(self, name, model):
        profile = self.profiles[name]
        if "disk_ple_mib" not in profile:
            return True
        if profile["engine"] == "basalt":
            # /v1/models is served before weights have finished loading.
            async with self.http.get(ENGINE + "/health", timeout=4) as response:
                if response.status != 200:
                    return False
                status = await response.json(content_type=None)
                if not status.get("loaded"):
                    return False
                actual = status.get("max_context")
        else:
            actual = model.get("meta", {}).get("n_ctx")
            if actual == 0:
                return False
        if actual != profile["context"]:
            LOG.error("%s reported a %s-token window, expected %d", name, actual, profile["context"])
            raise RuntimeError("Unexpected engine context")
        return True

    async def load(self, name, check=False, threads=None):
        if name == self.active:
            try:
                await systemctl("is-active", "--quiet", f"ai-model@{name}.service")
            except RuntimeError:
                self.active = None
        if name != self.active:
            await self.stop()
            if self.device == "cuda":
                async with asyncio.timeout(30):
                    while True:
                        proc = await asyncio.create_subprocess_exec(
                            "nvidia-smi", "--query-compute-apps=pid", "--format=csv,noheader",
                            stdout=asyncio.subprocess.PIPE)
                        try:
                            pids, _ = await proc.communicate()
                        except BaseException:
                            if proc.returncode is None:
                                proc.kill()
                                await proc.wait()
                            raise
                        if proc.returncode:
                            raise RuntimeError("NVIDIA driver unavailable")
                        if not pids.strip():
                            break
                        await asyncio.sleep(1)
            await asyncio.to_thread(capacity.plan, name, self.profiles[name], self.device, threads)
            self.active = name
            await systemctl("start", f"ai-model@{name}.service")
        # First launch of Strata also fetches the engine and its Compact pack.
        async with asyncio.timeout(7100 if check else 420):
            while True:
                try:
                    async with self.http.get(ENGINE + CATALOG, timeout=4) as response:
                        if response.status == 200:
                            models = (await response.json(content_type=None))["data"]
                            if models and await self.verify_window(name, models[0]):
                                return models[0]["id"]
                except (ClientError, TimeoutError):
                    pass
                await systemctl("is-active", "--quiet", f"ai-model@{name}.service")
                await asyncio.sleep(1)

    async def relay(self, request, url, body, headers=None):
        async with self.http.request(request.method, url, json=body, headers=headers,
                                     allow_redirects=False) as upstream:
            if upstream.status >= 500 and url == ENGINE + CHAT:
                raise RuntimeError("Engine failed")
            if upstream.status >= 400:
                return error(upstream.status, "Request rejected by gateway or engine")
            if request.path == CATALOG:
                data = await upstream.json()
                return web.json_response({"object": "list", "data": [
                    {"object": "model", "id": item["id"], "owned_by": "local"}
                    for item in data["data"] if item["id"] in self.ready()]})
            out = web.StreamResponse(headers={"Content-Type": upstream.headers.get(
                "Content-Type", "application/json"), "Cache-Control": "no-store"})
            request["response_started"] = True
            await out.prepare(request)
            try:
                # New API may close the connection on [DONE], before the engine's
                # HTTP EOF. Record the terminal SSE line before forwarding it.
                stream = upstream.content_type == "text/event-stream"
                chunks = upstream.content if stream else upstream.content.iter_any()
                async for chunk in chunks:
                    if stream and chunk.startswith(b"data:") and chunk[5:].strip() == b"[DONE]":
                        request["generation_finished"] = True
                    await out.write(chunk)
                request["generation_finished"] = True
                await out.write_eof()
            except BaseException:
                if request.transport:
                    request.transport.close()
                raise
            return out

    async def front(self, request):
        if not await self.allowed(request):
            return error(403, "Local network required")
        auth = request.headers.get("Authorization", "")
        if len(request.headers.getall("Authorization", [])) != 1 or not auth.startswith("Bearer sk-"):
            return error(401, "API key required")
        body = None
        if request.path == CHAT:
            body = await read_chat(request)
            # New API authenticates the key and its model grants first. The private
            # dispatcher checks readiness before starting an engine.
        return await self.relay(request, BASE + request.path, body, {"Authorization": auth})

    async def infer(self, request, name, body, check, threads):
        engine_id = await self.load(name, check, threads)
        payload = dict(body, model=engine_id)
        if check:
            async with self.http.post(ENGINE + CHAT, json=payload) as reply:
                result = await reply.json(content_type=None)
                if reply.status != 200 or not result.get("choices"):
                    raise RuntimeError("Smoke test failed")
                return web.json_response({"ready": name, "context": json.loads(capacity.PLAN.read_bytes())["context"]})
        return await self.relay(request, ENGINE + CHAT, payload)

    async def fallback(self, name):
        await self.stop()
        profiles = backend.profiles("cpu")
        if name not in backend.ready_names(profiles, "cpu"):
            LOG.warning("No compatible CPU weights for %s", name)
            return False
        backend.FALLBACK.touch()
        self.device, self.profiles = "cpu", profiles
        LOG.warning("CUDA failed for %s, using CPU until router restart", name)
        return True

    async def dispatch(self, request):
        auth = request.headers.get("Authorization", "")
        if not hmac.compare_digest(auth.encode(), ("Bearer " + self.secret).encode()):
            return error(401, "Invalid internal credential")
        if request.path == CATALOG:
            return web.json_response({"object": "list", "data": [
                {"id": a, "object": "model"} for a in sorted(self.ready())]})
        check = request.path == "/check"
        bench = request.path == "/benchmark"
        threads = None
        if bench:
            threads = int(request.headers.get("X-Threads", "0")) or None
        body = await read_chat(request)
        name = body["model"]
        if name not in (self.profiles if check else self.ready()):
            return error(404, "Unknown model")
        if self.pending >= 5:
            return error(429, "Inference queue full")
        self.pending += 1
        try:
            timeout = LONG_TIMEOUT if "disk_ple_mib" in self.profiles[name] else 900
            async with asyncio.timeout(7200 if check else timeout):
                async with self.queue:
                    with LOCK.open("a") as lock:
                        try:
                            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        except BlockingIOError:
                            return error(503, "Maintenance in progress")
                        try:
                            await self.set_power(True)
                            if check or bench:
                                await self.stop()
                            try:
                                return await self.infer(request, name, body, check, threads)
                            except capacity.InsufficientMemory:
                                # An admission refusal is not a GPU driver failure.
                                raise
                            except (OSError, RuntimeError, ClientError, TimeoutError,
                                    subprocess.SubprocessError, ValueError):
                                if (check or bench or self.device != "cuda" or request.transport is None
                                        or self.profiles[name].get("cuda_only")):
                                    raise
                                switched = await self.fallback(name)
                                if not switched or request.get("response_started"):
                                    raise
                                return await self.infer(request, name, body, False, None)
                        except BaseException:
                            # Abort unfinished work, but keep a completed model warm.
                            if not request.get("generation_finished"):
                                await self.stop()
                            raise
                        finally:
                            if bench:
                                await self.stop()
                            self.last_request = self.last_load = time.monotonic()
        finally:
            self.pending -= 1


def error(status, message):
    return web.json_response({"error": {"message": message, "type": "local_api"}}, status=status)


async def read_chat(request):
    body = await request.json()
    if not isinstance(body, dict) or not isinstance(body.get("model"), str) or not isinstance(
            body.get("messages"), list):
        raise web.HTTPBadRequest()
    return body


@web.middleware
async def failures(request, handler):
    try:
        return await handler(request)
    except capacity.InsufficientMemory as exc:
        LOG.warning("Memory guard: %s", exc)
        return error(503, str(exc))
    except (ValueError, UnicodeError):
        return error(400, "Invalid JSON")
    except TimeoutError:
        return error(504, "Request timed out")
    except (ClientError, OSError, RuntimeError, KeyError, subprocess.SubprocessError):
        LOG.error("Backend unavailable for %s", request.path)
        return error(503, "Backend unavailable")


def application(dispatcher, internal=False):
    app = web.Application(middlewares=[failures], client_max_size=8 * 1024**2)
    fn = dispatcher.dispatch if internal else dispatcher.front
    app.router.add_get(CATALOG, fn, allow_head=False)
    app.router.add_post(CHAT, fn)
    if internal:
        app.router.add_post("/check", fn)
        app.router.add_post("/benchmark", fn)
    return app


async def main():
    device = backend.mode()
    logging.basicConfig(level=logging.INFO)
    profiles = backend.profiles(device)
    secret = (Path(os.environ["CREDENTIALS_DIRECTORY"]) / "internal").read_text()
    async with ClientSession(timeout=ClientTimeout(total=None, sock_connect=5, sock_read=LONG_TIMEOUT + 60),
                             json_serialize=lambda obj: json.dumps(obj, ensure_ascii=False)) as http:
        router = Dispatcher(http, profiles, secret, device)
        router.tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        router.tls.minimum_version = ssl.TLSVersion.TLSv1_2
        router.refresh_tls()
        http_host = "0.0.0.0" if lan.HTTP.exists() else HOST
        for host, port, private in ((HOST, 18089, True), (http_host, 3001, False),
                                    ("0.0.0.0", lan.PORT, False)):
            runner = web.AppRunner(application(router, private), access_log=None, handler_cancellation=True)
            await runner.setup()
            await web.TCPSite(runner, host, port, ssl_context=router.tls if port == lan.PORT else None).start()
        await router.monitor()


if __name__ == "__main__":
    asyncio.run(main())
