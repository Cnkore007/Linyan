"""Opt-in foreground sampling for one live-screen session."""

import asyncio
from dataclasses import dataclass
import json
import time


_INTERVAL = 1.2
_MAX_AGE = 2.5
_MAX_IMAGE_CHARS = 1_500_000
_MAX_EDGE = 1344


@dataclass(frozen=True, repr=False)
class ScreenFrame:
    app: str
    key: str
    signature: str
    image: str
    captured_at: float


class ScreenObserver:
    def __init__(self, on_status=None, *, current=None, local=None, allowed=None):
        if current is None or local is None or allowed is None:
            from commands import current as current_window, local as run_local
            from lens import visual_target

            current = current or current_window
            local = local or run_local
            allowed = allowed or visual_target

        self._current = current
        self._local = local
        self._allowed = allowed
        self._on_status = on_status
        self._task = None
        self._sample = None
        self._state = 'off'
        self._changes = 0
        self._last_status = None

    @property
    def enabled(self):
        return self._task is not None and not self._task.done()

    @property
    def status(self):
        return {'state': self._state, 'changes': self._changes}

    def start(self):
        if self.enabled:
            return
        self._sample = None
        self._state = 'waiting'
        self._changes = 0
        self._last_status = None
        self._task = asyncio.create_task(self._run())

    async def close(self):
        task, self._task = self._task, None
        self._sample = None
        self._state = 'off'
        self._changes = 0
        if task is not None:
            task.cancel()
            # The sampler owns and reaps its current local helper subprocess.
            await asyncio.gather(task, return_exceptions=True)
            if self._task is None:
                await self._publish()

    async def _publish(self):
        status = self.status
        if self._on_status is not None and status != self._last_status:
            self._last_status = status
            try:
                await self._on_status(status)
            except (ConnectionError, RuntimeError):
                # The session can close while sending its final status.
                pass

    async def _run(self):
        try:
            await self._publish()
            while True:
                await self._poll()
                await self._publish()
                await asyncio.sleep(_INTERVAL)
        finally:
            if self._task is asyncio.current_task():
                self._sample = None
                self._state = 'off'

    async def _poll(self):
        try:
            app = await self._current()
            if not self._allowed(app):
                self._sample = None
                self._state = 'waiting'
                return
            if self._sample is not None and self._sample.app != app:
                self._sample = None
            started = time.monotonic()
            result = json.loads(await self._local('screen', 'see', app))
            if isinstance(result, dict) and result.get('error') in ('focus', 'self', 'window', 'changed', 'secure'):
                self._sample = None
                self._state = 'waiting'
                return
            sample = self._parse(app, result, started)
        except (OSError, ValueError, TypeError, asyncio.TimeoutError):
            sample = None

        if sample is None:
            self._sample = None
            self._state = 'unavailable'
            return

        previous = self._sample
        if previous and previous.key == sample.key and previous.signature != sample.signature:
            self._changes += 1
        self._sample = sample
        self._state = 'observing'

    @staticmethod
    def _parse(app, result, captured_at):
        if not isinstance(result, dict) or 'error' in result or time.monotonic() - captured_at > _MAX_AGE:
            return None
        key, signature, image = (result.get(name) for name in ('key', 'hash', 'image'))
        width, height = result.get('w'), result.get('h')
        if not isinstance(key, str) or not 0 < len(key) <= 200:
            return None
        if not isinstance(signature, str) or not 0 < len(signature) <= 128:
            return None
        if not isinstance(image, str) or not 0 < len(image) <= _MAX_IMAGE_CHARS:
            return None
        if any(type(edge) is not int or not 0 < edge <= _MAX_EDGE for edge in (width, height)):
            return None
        return ScreenFrame(app, key, signature, image, captured_at)

    def is_current(self, frame):
        latest = self._sample
        return bool(self.enabled and latest and latest.app == frame.app and latest.key == frame.key
                    and latest.signature == frame.signature and time.monotonic() - frame.captured_at <= _MAX_AGE)

    async def frame(self, app, key):
        """Borrow one recent sample after a fresh foreground identity check."""
        sample = self._sample
        if sample is None or (sample.app, sample.key) != (app, key) or not self.is_current(sample):
            return None
        try:
            check = json.loads(await self._local('screen', 'check', app))
            valid = isinstance(check, dict) and 'error' not in check and check.get('key') == key
        except (OSError, ValueError, TypeError, asyncio.TimeoutError):
            valid = False
        if not valid:
            if self._sample is sample:
                self._sample = None
            return None
        return sample if self.is_current(sample) else None
